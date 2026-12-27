package txpoc_test

import (
	"context"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	auditMarker = "auditpoc-marker"

	mechQueryStart   = "queryStart"
	mechQueryEnd     = "queryEnd"
	mechPrepareStart = "prepareStart"
	mechPrepareEnd   = "prepareEnd"
	mechBatchStart   = "batchStart"
	mechBatchQuery   = "batchQuery"
	mechBatchEnd     = "batchEnd"
	mechCopyStart    = "copyStart"
	mechCopyEnd      = "copyEnd"
	mechAcquired     = "acquired"
	mechStatement    = "statement"
)

var (
	errNotPgxConn   = xerrors.New("not a pgx connection")
	statementNotice = regexp.MustCompile(`(?s)^(?:statement|execute [^:]*): (.*)$`)

	batchErrorCount    = regexp.MustCompile(`\{[^}\n]*"batch"[^}\n]*\} value=(\d+)`)
	batchDurationCount = regexp.MustCompile(`\{[^}\n]*"batch"[^}\n]*\} count=(\d+)`)
	copyDurationCount  = regexp.MustCompile(`\{[^}\n]*"copy"[^}\n]*\} count=(\d+)`)
	copySpan           = regexp.MustCompile(`(?m)^\S+ "copy_from [^\n]*$`)
	unfinishedCopySpan = regexp.MustCompile(`(?m)^\S+ "copy_from [^\n]* unfinished$`)
)

type mechKey struct{}

type mechEvent struct {
	kind   string
	sql    string
	tagged bool
	failed bool
}

type mechRecorder struct {
	mu     sync.Mutex
	events []mechEvent
}

func (r *mechRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.add(ctx, mechQueryStart, d.SQL, nil)
	return ctx
}

func (r *mechRecorder) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	r.add(ctx, mechQueryEnd, "", d.Err)
}

func (r *mechRecorder) TracePrepareStart(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareStartData) context.Context {
	r.add(ctx, mechPrepareStart, d.SQL, nil)
	return ctx
}

func (r *mechRecorder) TracePrepareEnd(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareEndData) {
	r.add(ctx, mechPrepareEnd, "", d.Err)
}

func (r *mechRecorder) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	r.add(ctx, mechBatchStart, "", nil)
	return ctx
}

func (r *mechRecorder) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchQueryData) {
	r.add(ctx, mechBatchQuery, d.SQL, d.Err)
}

func (r *mechRecorder) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchEndData) {
	r.add(ctx, mechBatchEnd, "", d.Err)
}

func (r *mechRecorder) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	r.add(ctx, mechCopyStart, "", nil)
	return ctx
}

func (r *mechRecorder) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceCopyFromEndData) {
	r.add(ctx, mechCopyEnd, "", d.Err)
}

func (*mechRecorder) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return ctx
}

func (r *mechRecorder) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, d pgxpool.TraceAcquireEndData) {
	r.add(ctx, mechAcquired, "", d.Err)
}

func (r *mechRecorder) add(ctx context.Context, kind, sql string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, mechEvent{kind: kind, sql: sql, tagged: ctx.Value(mechKey{}) != nil, failed: err != nil})
}

func (r *mechRecorder) onNotice(_ *pgconn.PgConn, n *pgconn.Notice) {
	if m := statementNotice.FindStringSubmatch(n.Message); m != nil {
		r.add(context.Background(), mechStatement, m[1], nil)
	}
}

func (r *mechRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = nil
}

func (r *mechRecorder) snapshot() []mechEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]mechEvent(nil), r.events...)
}

func (r *mechRecorder) count(kind string) int {
	n := 0
	for _, e := range r.snapshot() {
		if e.kind == kind {
			n++
		}
	}
	return n
}

func statementsPerQuery(events []mechEvent) map[string][]int {
	per := map[string][]int{}
	current, open, seen := "", false, 0
	for _, e := range events {
		switch e.kind {
		case mechQueryStart:
			current, open, seen = e.sql, true, 0
		case mechStatement:
			if open && e.sql == current {
				seen++
			}
		case mechQueryEnd:
			per[current] = append(per[current], seen)
			open = false
		}
	}
	return per
}

func statementsPerBatchQuery(events []mechEvent) []int {
	var per []int
	seen, open := 0, false
	for _, e := range events {
		switch e.kind {
		case mechBatchStart:
			open = true
		case mechStatement:
			if open {
				seen++
			}
		case mechBatchQuery:
			per = append(per, seen)
			seen = 0
		}
	}
	return per
}

func taggedContext() context.Context {
	return context.WithValue(context.Background(), mechKey{}, true)
}

func newMechEnv(t *testing.T) (*pocEnv, *mechRecorder) {
	t.Helper()
	rec := &mechRecorder{}
	return newPocEnv(t, envOptions{maxConns: 1, tracer: rec, statementLog: rec.onNotice, quiet: true}), rec
}

func (e *pocEnv) withPgxConn(ctx context.Context, fn func(*pgx.Conn) error) error {
	conn, err := e.sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return conn.Raw(func(raw any) error {
		c, ok := raw.(*stdlib.Conn)
		if !ok {
			return errNotPgxConn
		}
		return fn(c.Conn())
	})
}

func TestAuditPoCMechanism(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("M-01 GORM の文も tx の制御も、呼び出しごとに文の記録が 1 件届く", mechGorm)
		t.Run("M-02 Batch の文ごとに、結果を読む区間に文の記録が 1 件届く", mechBatch)
		t.Run("M-03 COPY の本体に文の記録が届く", mechCopy)
		t.Run("M-04 接続の準備と Ping の文の記録を数える", mechConnect)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("M-05 Batch の途中の文をサーバーが拒否したときの通知を数える", mechBatchRejected)
		t.Run("M-06 Batch の結果の読み取りだけが失敗したときの通知を数える", mechBatchReadFailed)
		t.Run("M-07 準備で失敗した Batch を閉じたときの終わりの通知を数える", mechBatchPrepareFailed)
		t.Run("M-08 準備で失敗した COPY の終わりの通知を数える", mechCopyPrepareFailed)
		t.Run("M-09 実行中に取り消した文の記録を数える", mechCanceled)
		t.Run("M-10 範囲外の整数は文の記録が無いまま失敗する", mechEncodeFailed)
		t.Run("M-11 目印を文と引数とエラーに載せてサーバーへ送る", mechMarker)
		t.Run("M-12 準備で失敗した Batch を閉じたときの otelpgx のエラー数と時間の記録を数える", mechBatchPrepareFailedMetrics)
		t.Run("M-13 準備で失敗した COPY の otelpgx の span が終了したかを記録する", mechCopyPrepareFailedSpan)
	})
}

func mechGorm(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	key := uniqueKey(t)
	const read = "SELECT aggregate_id FROM outbox WHERE aggregate_id = $1"
	rec.reset()

	require.NoError(t, env.mgr.Do(taggedContext(), func(ctx context.Context) error {
		db, err := gormTx(ctx)
		if err != nil {
			return err
		}
		if err := query.Use(db).Outbox.WithContext(ctx).Create(newOutboxModel(key, "http")); err != nil {
			return err
		}
		rows, err := db.Raw("SELECT aggregate_id FROM outbox WHERE aggregate_id = ?", key).Rows()
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var got string
			if err := rows.Scan(&got); err != nil {
				return err
			}
		}
		return rows.Err()
	}))

	events := rec.snapshot()
	per := statementsPerQuery(events)
	assert.Len(t, per, 4)
	for sql, counts := range per {
		assert.Equal(t, []int{1}, counts, sql)
	}
	assert.Contains(t, per, "begin")
	assert.Contains(t, per, "commit")
	assert.Contains(t, per, read)
	untagged := 0
	for _, e := range events {
		if e.kind == mechQueryStart && !e.tagged {
			untagged++
		}
	}
	assert.Equal(t, 0, untagged)
	assert.Equal(t, 1, env.outboxRows(t, key))
	recordEvidence(t, "M-01", map[string]any{"queries": len(per), "untagged": untagged, "prepares": rec.count(mechPrepareStart)})
}

func mechBatch(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		b := &pgx.Batch{}
		b.Queue("SELECT $1::text", "first")
		b.Queue("SELECT $1::text", "second")
		b.Queue("SELECT $1::int", 3)
		br := c.SendBatch(taggedContext(), b)
		for range b.Len() {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return err
			}
		}
		return br.Close()
	}))

	per := statementsPerBatchQuery(rec.snapshot())
	assert.Equal(t, []int{1, 1, 1}, per)
	assert.Equal(t, 1, rec.count(mechBatchEnd))
	recordEvidence(t, "M-02", map[string]any{
		"perQuery": per, "batchEnds": rec.count(mechBatchEnd), "prepares": rec.count(mechPrepareStart),
	})
}

func mechCopy(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	key := uniqueKey(t)

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		_, err := c.CopyFrom(
			taggedContext(), pgx.Identifier{"outbox"},
			[]string{"aggregate_type", "aggregate_id", "event_type", "payload", "delivery_channel"},
			pgx.CopyFromRows([][]any{{"txpoc", key, "txpoc.v1", "{}", "http"}, {"txpoc", key, "txpoc.v1", "{}", "http"}}),
		)
		return err
	}))

	assert.Equal(t, 1, rec.count(mechStatement))
	assert.Equal(t, 1, rec.count(mechCopyEnd))
	assert.Equal(t, 2, env.outboxRows(t, key))
	recordEvidence(t, "M-03", map[string]any{
		"statements": rec.count(mechStatement), "copyEnds": rec.count(mechCopyEnd), "prepares": rec.count(mechPrepareStart),
	})
}

func mechConnect(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	connected := rec.snapshot()
	require.NotEmpty(t, connected)

	untraced := 0
	for _, e := range connected {
		if e.kind == mechStatement && e.sql == pingSQL {
			untraced++
		}
	}
	rec.reset()
	require.NoError(t, env.measured.Ping(taggedContext()))
	recordEvidence(t, "M-04", map[string]any{
		"connectQueries": len(statementsPerQuery(connected)), "connectPings": untraced,
		"pingStatements": rec.count(mechStatement), "pingQueries": rec.count(mechQueryStart), "pingAcquires": rec.count(mechAcquired),
	})
}

func mechBatchRejected(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	var closeErr error

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		b := &pgx.Batch{}
		b.Queue("SELECT $1::int", 1)
		b.Queue("SELECT 1 / $1::int", 0)
		b.Queue("SELECT $1::int", 3)
		br := c.SendBatch(taggedContext(), b)
		for range b.Len() {
			_, _ = br.Exec()
		}
		closeErr = br.Close()
		return nil
	}))

	require.Error(t, closeErr)
	per := statementsPerBatchQuery(rec.snapshot())
	recordEvidence(t, "M-05", map[string]any{
		"perQuery": per, "statements": rec.count(mechStatement), "batchEnds": rec.count(mechBatchEnd),
	})
}

func mechBatchReadFailed(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	var scanErr, closeErr error

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		b := &pgx.Batch{}
		b.Queue("SELECT $1::text", "not a number")
		b.Queue("SELECT $1::text", "second")
		br := c.SendBatch(taggedContext(), b)
		var n int
		scanErr = br.QueryRow().Scan(&n)
		closeErr = br.Close()
		return nil
	}))

	require.Error(t, scanErr)
	per := statementsPerBatchQuery(rec.snapshot())
	recordEvidence(t, "M-06", map[string]any{
		"perQuery": per, "statements": rec.count(mechStatement), "batchEnds": rec.count(mechBatchEnd), "closeFailed": closeErr != nil,
	})
}

func mechBatchPrepareFailed(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	var closeErr error

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		b := &pgx.Batch{}
		b.Queue("SELECT $1::int", 1)
		b.Queue("SELEC $1::int", 2)
		closeErr = c.SendBatch(taggedContext(), b).Close()
		return nil
	}))

	require.Error(t, closeErr)
	recordEvidence(t, "M-07", map[string]any{
		"statements": rec.count(mechStatement), "batchQueries": rec.count(mechBatchQuery),
		"batchEnds": rec.count(mechBatchEnd), "prepares": rec.count(mechPrepareStart),
	})
}

func mechCopyPrepareFailed(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	var copyErr error

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		rec.reset()
		_, copyErr = c.CopyFrom(
			taggedContext(), pgx.Identifier{"outbox"}, []string{"no_such_column"}, pgx.CopyFromRows([][]any{{"x"}}),
		)
		return nil
	}))

	require.Error(t, copyErr)
	recordEvidence(t, "M-08", map[string]any{
		"copyStarts": rec.count(mechCopyStart), "copyEnds": rec.count(mechCopyEnd), "statements": rec.count(mechStatement),
	})
}

func mechCanceled(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	ctx, cancel := context.WithCancel(taggedContext())
	defer cancel()
	rec.reset()

	done := make(chan error, 1)
	go func() {
		_, err := env.sqlDB.ExecContext(ctx, "SELECT pg_sleep(30)")
		done <- err
	}()
	require.Eventually(t, func() bool {
		_, sleeping := env.sleepingBackend(t)
		return sleeping
	}, 10*time.Second, 20*time.Millisecond)
	cancel()

	require.Error(t, <-done)
	recordEvidence(t, "M-09", map[string]any{
		"statements": rec.count(mechStatement), "queryEnds": rec.count(mechQueryEnd),
	})
}

func mechEncodeFailed(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	const stmt = "SELECT $1::int4"
	var sendErr error

	require.NoError(t, env.withPgxConn(taggedContext(), func(c *pgx.Conn) error {
		if _, err := c.Exec(taggedContext(), stmt, int64(1)); err != nil {
			return err
		}
		rec.reset()
		_, sendErr = c.Exec(taggedContext(), stmt, int64(1)<<40)
		return nil
	}))

	require.Error(t, sendErr)
	var pgErr *pgconn.PgError
	rejected := xerrors.As(sendErr, &pgErr)
	assert.False(t, rejected)
	assert.Equal(t, 0, rec.count(mechStatement))
	recordEvidence(t, "M-10", map[string]any{
		"serverRejected": rejected, "safeToRetry": pgconn.SafeToRetry(sendErr),
		"queryStarts": rec.count(mechQueryStart), "queryEnds": rec.count(mechQueryEnd), "statements": rec.count(mechStatement),
	})
}

func mechMarker(t *testing.T) {
	t.Parallel()
	env, rec := newMechEnv(t)
	ctx := taggedContext()
	values := env.canaries(t, auditMarker)
	rec.reset()

	exec := func(db driver.DatabaseDriver, sql string, args ...any) error {
		_, err := db.Exec(ctx, sql, args...)
		return err
	}
	require.NoError(t, exec(env.measured, "SELECT '"+values.raw+"'"))
	require.NoError(t, exec(env.measured, "SELECT $1::text", values.bind))
	require.Error(t, exec(env.measured, "SELECT ($1::text)::int", values.failure))
	require.Error(t, exec(env.measured, "SELEC '"+values.raw+"'"))

	statements := map[string]int{}
	for _, e := range rec.snapshot() {
		if e.kind == mechStatement {
			statements[e.sql]++
		}
	}
	assert.Equal(t, 1, statements["SELECT '"+values.raw+"'"])
	assert.Equal(t, 1, statements["SELECT $1::text"])
	recordEvidence(t, "M-11", map[string]any{"statements": len(statements)})
}

func newOtelEnv(t *testing.T) (*pocEnv, *testkit.SpanRecorder, *testkit.MetricRecorder) {
	t.Helper()
	spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
	tracer := observability.NewPgxTracer(spans.TracerProvider(), metrics.MeterProvider())
	return newPocEnv(t, envOptions{maxConns: 1, tracer: tracer}), spans, metrics
}

func sumOf(t *testing.T, pattern *regexp.Regexp, text string) int {
	t.Helper()
	total := 0
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		n, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		total += n
	}
	return total
}

func mechBatchPrepareFailedMetrics(t *testing.T) {
	t.Parallel()
	env, spans, metrics := newOtelEnv(t)
	ctx, end := spans.StartSpan(context.Background(), "request")
	defer end()
	var closeErr error

	require.NoError(t, env.withPgxConn(ctx, func(c *pgx.Conn) error {
		b := &pgx.Batch{}
		b.Queue("SELEC $1::int", 1)
		closeErr = c.SendBatch(ctx, b).Close()
		return nil
	}))

	require.Error(t, closeErr)
	rendered := metrics.Render(t)
	errorCount, durations := sumOf(t, batchErrorCount, rendered), sumOf(t, batchDurationCount, rendered)
	assert.Equal(t, 2, errorCount)
	assert.Equal(t, 2, durations)
	recordEvidence(t, "M-12", map[string]any{
		"batchErrors": errorCount, "batchDurations": durations,
	})
}

func mechCopyPrepareFailedSpan(t *testing.T) {
	t.Parallel()
	env, spans, metrics := newOtelEnv(t)
	ctx, end := spans.StartSpan(context.Background(), "request")
	defer end()
	var copyErr error

	require.NoError(t, env.withPgxConn(ctx, func(c *pgx.Conn) error {
		_, copyErr = c.CopyFrom(ctx, pgx.Identifier{"outbox"}, []string{"no_such_column"}, pgx.CopyFromRows([][]any{{"x"}}))
		return nil
	}))

	require.Error(t, copyErr)
	rendered := spans.Render()
	started := len(copySpan.FindAllString(rendered, -1))
	unfinished, durations := len(unfinishedCopySpan.FindAllString(rendered, -1)), sumOf(t, copyDurationCount, metrics.Render(t))
	assert.Equal(t, 1, started)
	assert.Equal(t, 1, unfinished)
	assert.Equal(t, 0, durations)
	recordEvidence(t, "M-13", map[string]any{
		"copySpans": started, "unfinishedCopySpans": unfinished, "copyDurations": durations,
	})
}
