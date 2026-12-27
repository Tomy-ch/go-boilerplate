package txpoc_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	selectOutbox  = `FROM "outbox" AS "o"`
	limitTimeout  = "SET LOCAL lock_timeout = "
	resetTimeout  = "SET LOCAL lock_timeout TO DEFAULT"
	outboxPending = "pending"
)

var sharedClaim claimRun

type (
	// openTx は、work を終えた後、release を閉じるか ctx が終わるまで開いたままの tx です。
	openTx struct {
		pid                    int
		xact                   string
		attempts               int
		err                    error
		ready, worked, release chan struct{}
		done                   chan struct{}
	}

	// outboxSeed は、Outbox の 1 行です。key が空なら順序の鍵を NULL にし、later なら次の試行を先の時刻にします。
	outboxSeed struct {
		name, key string
		sequence  int64
		status    string
		later     bool
	}

	// connState は、測る側の接続の番号と lock_timeout です。
	connState struct {
		pid     int
		timeout string
	}

	// claimContention は、別の tx が未確定で持つキーを登録したときの結果です。
	// claimWindow は、上限を決めた後の、登録とその tx の終わりだけの通信です。
	claimContention struct {
		window        txpoc.PGWindow
		claimWindow   txpoc.PGWindow
		claimed       bool
		err           error
		before, after connState
	}

	// claimRun は、時間切れを 1 回だけ測り、エラーの契約（PG-Z03）と設定の契約（PG-L04）で同じ値を使います。
	claimRun struct {
		once     sync.Once
		measured bool
		result   claimContention
	}
)

func (r *claimRun) measure(t *testing.T) claimContention {
	t.Helper()
	r.once.Do(func() {
		r.result = contendClaim(t)
		r.measured = !t.Failed()
	})
	require.True(t, r.measured, "時間切れの測定が、先に失敗した")
	return r.result
}

// begin は、測る側の接続で tx を始め、work を動かします。release の後は、end を返して終わります。
func (e *pgEnv) begin(ctx context.Context, t *testing.T, end error, work func(context.Context, *gorm.DB) error) *openTx {
	t.Helper()
	x := &openTx{ready: make(chan struct{}), worked: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(x.done)
		x.err = e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
			x.attempts++
			tx, err := ctxTx(ctx)
			if err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid(), pg_current_xact_id()::text").Scan(&x.pid, &x.xact); err != nil {
				return err
			}
			close(x.ready)
			if err := work(ctx, db); err != nil {
				return err
			}
			close(x.worked)
			select {
			case <-x.release:
				return end
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	t.Cleanup(func() { waitClosed(t, x.done, "tx の終わり") })
	select {
	case <-x.ready:
	case <-x.done:
		require.NoError(t, x.err)
	}
	return x
}

func (x *openTx) awaitWork(t *testing.T) {
	t.Helper()
	select {
	case <-x.worked:
	case <-x.done:
		require.NoError(t, x.err)
		require.Fail(t, "tx が、文を終える前に終わった")
	}
}

func (x *openTx) hasWorked() bool {
	select {
	case <-x.worked:
		return true
	default:
		return false
	}
}

func (x *openTx) finish(t *testing.T) error {
	t.Helper()
	close(x.release)
	waitClosed(t, x.done, "tx の終わり")
	return x.err
}

// contention は、2 つの tx が別のもので、どちらも開いていて、second が first を待つことを調べます。
func (e *pgEnv) contention(ctx context.Context, t *testing.T, first, second *openTx) map[string]any {
	t.Helper()
	blocked := e.blockedBy(ctx, t, first.pid, second)
	seen := e.overlap(ctx, t, first, second)
	seen["blockedByFirst"] = blocked
	return seen
}

// blockedBy は、x が、pid の接続の持つロックを待てば真、待たずに文を終えれば偽です。
// ctx の期限までにどちらも見えなければ、遅いだけなのか分からないので、試験を止めます。
func (e *pgEnv) blockedBy(ctx context.Context, t *testing.T, pid int, x *openTx) bool {
	t.Helper()
	for {
		var blocked bool
		require.NoError(t, e.admin.QueryRow(ctx, "SELECT $1 = ANY(pg_blocking_pids($2))", pid, x.pid).Scan(&blocked))
		if blocked {
			return true
		}
		select {
		case <-x.worked:
			return false
		case <-x.done:
			require.NoError(t, x.err)
			require.Fail(t, "tx が、文を終える前に終わった")
		case <-time.After(copyPoll):
		}
	}
}

// watchWait は、waiter の接続が holder の接続を待つところを、返した関数を呼ぶまで調べ続けます。
// 1 回目の問い合わせが済んでから戻るので、その後に送る文の待ちを、準備の遅れで見逃しません。
func (e *pgEnv) watchWait(ctx context.Context, holder, waiter int) (func() (bool, error), error) {
	poll := func() (bool, error) {
		var blocked bool
		err := e.admin.QueryRow(ctx, "SELECT $1 = ANY(pg_blocking_pids($2))", holder, waiter).Scan(&blocked)
		return blocked, err
	}
	if _, err := poll(); err != nil {
		return nil, err
	}
	var (
		seen    bool
		pollErr error
	)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			if seen, pollErr = poll(); seen || pollErr != nil {
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(copyPoll):
			}
		}
	}()
	return func() (bool, error) {
		close(stop)
		<-done
		return seen, pollErr
	}, nil
}

// rollbackHeld は、ロックを持つ tx を取り消します。試験の期限が過ぎた後でも取り消せるよう、別の期限を使います。
func rollbackHeld(ctx context.Context, tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), copyWait)
	defer cancel()
	_ = tx.Rollback(ctx)
}

func (e *pgEnv) overlap(ctx context.Context, t *testing.T, first, second *openTx) map[string]any {
	t.Helper()
	var open int
	require.NoError(t, e.admin.QueryRow(ctx,
		"SELECT count(*) FROM pg_stat_activity WHERE pid = ANY($1) AND xact_start IS NOT NULL", []int{first.pid, second.pid}).Scan(&open))
	return map[string]any{"distinctTx": first.pid != second.pid && first.xact != second.xact, "overlapped": open == 2}
}

func productNames(rows []*model.Product) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

// updateWithin は、別の接続の tx で sql を実行し、1 行を更新できたかを返します。ロックを待つなら、1 秒で諦めます。
func (e *pgEnv) updateWithin(ctx context.Context, t *testing.T, sql string) bool {
	t.Helper()
	tx, err := e.admin.Begin(ctx)
	require.NoError(t, err)
	defer rollbackHeld(ctx, tx)
	_, err = tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'")
	require.NoError(t, err)
	tag, err := tx.Exec(ctx, e.expand(sql))
	return err == nil && tag.RowsAffected() == 1 && tx.Commit(ctx) == nil
}

func lockWork(ids ...uuid.UUID) func(context.Context, *gorm.DB) error {
	return func(ctx context.Context, db *gorm.DB) error {
		_, err := lockProducts(ctx, db, ids)
		return err
	}
}

func TestPgPoCLockOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("逆順に渡しても、ID の昇順で返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedCatalog(ctx, t, 4)
			var rows []*model.Product
			mark := env.tap.Mark()
			require.NoError(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				var err error
				rows, err = lockProducts(ctx, db, []uuid.UUID{fixedID(t, 3), fixedID(t, 2), fixedID(t, 1)})
				return err
			}))
			recordPg(t, "PG-L01/order", pgRecord(formGenClause, env.tap.Since(mark), map[string]any{"ids": productNames(rows)}))
		})

		t.Run("対象の商品だけをロックし、結合した相手とほかの商品はロックしない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedCatalog(ctx, t, 2)
			mark := env.tap.Mark()
			first := env.begin(ctx, t, nil, lockWork(fixedID(t, 1)))
			first.awaitWork(t)
			second := env.begin(ctx, t, nil, func(ctx context.Context, _ *gorm.DB) error {
				return execInTx(ctx, "UPDATE products SET quantity = 0 WHERE name = 'p1'")
			})
			blocked := env.contention(ctx, t, first, second)["blockedByFirst"]
			joined := env.updateWithin(ctx, t, "UPDATE {product_statuses} SET name = 'changed'") &&
				env.updateWithin(ctx, t, "UPDATE {product_categories} SET name = 'changed'")
			others := env.updateWithin(ctx, t, "UPDATE {products} SET quantity = 0 WHERE name = 'p2'")
			require.NoError(t, first.finish(t))
			require.NoError(t, second.finish(t))
			recordPg(t, "PG-L01/target-only", pgRecord(formGenClause, env.tap.Since(mark), map[string]any{
				"targetBlocked": blocked, "joinedUpdated": joined, "othersUpdated": others,
			}))
		})

		t.Run("逆順に渡した 2 本が重なっても、デッドロックにならない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedCatalog(ctx, t, 3)
			// 真ん中の行を先に取り、1 本目を途中で止める。渡した順にロックする書き方なら、
			// 1 本目は p3、2 本目は p1 を持ったまま、真ん中の行の後で互いを待つ。
			gate, err := env.admin.Begin(ctx)
			require.NoError(t, err)
			defer rollbackHeld(ctx, gate)
			_, err = gate.Exec(ctx, env.expand("SELECT 1 FROM {products} WHERE name = 'p2' FOR UPDATE"))
			require.NoError(t, err)
			var gatePID int
			require.NoError(t, gate.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&gatePID))

			mark := env.tap.Mark()
			first := env.begin(ctx, t, nil, lockWork(fixedID(t, 3), fixedID(t, 2), fixedID(t, 1)))
			require.True(t, env.blockedBy(ctx, t, gatePID, first))
			second := env.begin(ctx, t, nil, lockWork(fixedID(t, 1), fixedID(t, 2), fixedID(t, 3)))
			seen := env.contention(ctx, t, first, second)
			require.NoError(t, gate.Rollback(ctx))
			require.NoError(t, first.finish(t))
			require.NoError(t, second.finish(t))
			w := env.tap.Since(mark)
			seen["attempts"], seen["deadlocks"] = []int{first.attempts, second.attempts}, countState(w, "40P01")
			recordPg(t, "PG-L01/no-deadlock", pgRecord(formGenClause, w, seen))
		})
	})
}

// assertSentOrder は、parts のそれぞれを含む文を、この順に 1 回ずつ送ったことを確かめます。
func assertSentOrder(t *testing.T, w txpoc.PGWindow, parts ...string) {
	t.Helper()
	last := -1
	for _, part := range parts {
		assert.Len(t, sentEvents(w, part), 1)
		at := slices.IndexFunc(w.Events, func(e pgverify.Event) bool { return e.Kind == "sent" && strings.Contains(e.SQLShape, part) })
		assert.Greater(t, at, last, part)
		last = at
	}
}

func countState(w txpoc.PGWindow, state string) int {
	n := 0
	for _, e := range w.Events {
		if e.SQLState == state {
			n++
		}
	}
	return n
}

// seedOutbox は、rows を渡した順に入れます。payload・headers・試行回数・作成時刻は、行ごとに違う固定の値です。
func (e *pgEnv) seedOutbox(ctx context.Context, t *testing.T, rows ...outboxSeed) {
	t.Helper()
	for i, row := range rows {
		var (
			key      *string
			sequence *int64
		)
		if row.key != "" {
			key, sequence = &row.key, &row.sequence
		}
		next := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
		if row.later {
			next = time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
		}
		e.seedSQL(ctx, t, `INSERT INTO {outbox} (message_id, aggregate_type, aggregate_id, event_type, payload, headers,
status, attempts, created_at, delivery_channel, ordering_key, ordering_sequence, next_attempt_at)
VALUES (id($1::int), 'sample', $2, 'created', jsonb_build_object('n', $1::int), jsonb_build_object('h', $1::int),
$3, $1::int, timestamptz '2026-01-02 03:04:05.123456+00' + $1::int * interval '1 day', 'http', $4, $5, $6)`,
			i+1, row.name, row.status, key, sequence, next)
	}
}

func outboxNames(rows []*model.Outbox) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.AggregateID)
	}
	return names
}

// claimWork は、Outbox を limit 件まで取り、取れた行の名前を out に入れます。
func claimWork(out *[]string, limit int) func(context.Context, *gorm.DB) error {
	return func(ctx context.Context, db *gorm.DB) error {
		rows, err := claimOutbox(ctx, db, limit)
		*out = outboxNames(rows)
		return err
	}
}

func (e *pgEnv) claimOnce(ctx context.Context, t *testing.T, limit int) ([]*model.Outbox, txpoc.PGWindow) {
	t.Helper()
	var rows []*model.Outbox
	mark := e.tap.Mark()
	require.NoError(t, e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		var err error
		rows, err = claimOutbox(ctx, db, limit)
		return err
	}))
	return rows, e.tap.Since(mark)
}

func freeOutbox() []outboxSeed {
	return []outboxSeed{
		{name: "o1", key: "k1", sequence: 1, status: outboxPending},
		{name: "o2", key: "k2", sequence: 1, status: outboxPending},
		{name: "o3", key: "k3", sequence: 1, status: outboxPending},
		{name: "o4", key: "k4", sequence: 1, status: outboxPending},
	}
}

func TestPgPoCOutboxClaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 本の tx は、待たずに別の行を取る", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedOutbox(ctx, t, freeOutbox()...)
			var one, two []string
			mark := env.tap.Mark()
			first := env.begin(ctx, t, nil, claimWork(&one, 2))
			first.awaitWork(t)
			second := env.begin(ctx, t, nil, claimWork(&two, 2))
			blocked := env.blockedBy(ctx, t, first.pid, second)
			seen := env.overlap(ctx, t, first, second)
			require.NoError(t, first.finish(t))
			require.NoError(t, second.finish(t))
			seen["first"], seen["second"], seen["secondBlocked"] = one, two, blocked
			recordPg(t, "PG-L02/disjoint", pgRecord(formGenClause, env.tap.Since(mark), seen))
		})

		t.Run("現行と同じ 9 列の値を返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedOutbox(ctx, t, freeOutbox()...)
			rows, w := env.claimOnce(ctx, t, 1)
			require.Len(t, rows, 1)
			got := *rows[0]
			got.CreatedAt = got.CreatedAt.UTC()
			want := model.Outbox{
				ID: 1, MessageID: fixedID(t, 1), AggregateType: "sample", AggregateID: "o1", EventType: "created",
				Payload: `{"n": 1}`, Headers: `{"h": 1}`, Attempts: 1,
				CreatedAt: time.Date(2026, time.January, 3, 3, 4, 5, 123456000, time.UTC),
			}
			list, _, _ := strings.Cut(sentShape(t, w, selectOutbox), " FROM ")
			recordPg(t, "PG-L02/columns", pgRecord(formGenClause, w, map[string]any{
				"columns": len(strings.Split(list, ",")), "valuesMatch": assert.ObjectsAreEqual(want, got),
			}))
			assert.Equal(t, want, got)
		})

		t.Run("取った tx が取り消されたら、同じ行を取り直せる", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedOutbox(ctx, t, freeOutbox()...)
			var released []string
			require.ErrorIs(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				require.NoError(t, claimWork(&released, 2)(ctx, db))
				return errPgRollback
			}), errPgRollback)
			require.Equal(t, []string{"o1", "o2"}, released)
			rows, w := env.claimOnce(ctx, t, 2)
			recordPg(t, "PG-L02/after-release", pgRecord(formGenClause, w, map[string]any{"ids": outboxNames(rows)}))
		})
	})
}

func TestPgPoCNowait(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロック中の行は、時間切れの設定が無くても、すぐに 55P03 で失敗する", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedCatalog(ctx, t, 1)
			target := fixedID(t, 1)
			first := env.begin(ctx, t, nil, lockWork(target))
			first.awaitWork(t)
			var (
				timeout string
				seen    map[string]any
				lockErr error
			)
			mark := env.tap.Mark()
			entered, check := make(chan struct{}), make(chan struct{})
			second := env.begin(ctx, t, nil, func(ctx context.Context, db *gorm.DB) error {
				if err := execInTx(ctx, "SET LOCAL lock_timeout = 0"); err != nil {
					return err
				}
				if err := db.Raw("SHOW lock_timeout").Scan(&timeout).Error; err != nil {
					return err
				}
				close(entered)
				select {
				case <-check:
				case <-ctx.Done():
					return ctx.Err()
				}
				lockErr = lockProductNowait(ctx, db, target)
				return lockErr
			})
			waitClosed(t, entered, "2 本目の設定")
			seen = env.overlap(ctx, t, first, second)
			close(check)
			waitClosed(t, second.done, "2 本目の終わり")
			w := env.tap.Since(mark)
			require.NoError(t, first.finish(t))
			requireSQLState(t, lockErr, "55P03")
			seen["sqlState"], seen["lockTimeout"] = tapSQLState(w), timeout
			recordPg(t, "PG-L03/nowait", pgRecord(formGenClause, w, seen))
		})
	})
}

// boundedClaim は、現行と同じ順で、待つ上限を setup で決めてからキーを登録し、成功したときだけ上限を既定に戻します。
// 失敗した tx は文を受け付けないので、戻す文を送りません。beforeClaim は、登録の直前に呼びます。
func boundedClaim(ctx context.Context, db *gorm.DB, setup string, beforeClaim func(context.Context) error) (bool, error) {
	if _, err := execFixed(ctx, db, setup); err != nil {
		return false, err
	}
	if err := beforeClaim(ctx); err != nil {
		return false, err
	}
	claimed, err := claim(ctx, db, keyScope, "k1")
	if err != nil {
		return false, err
	}
	_, err = execFixed(ctx, db, "claim/reset_wait")
	return claimed, err
}

func showTimeout(ctx context.Context) (string, error) {
	tx, err := ctxTx(ctx)
	if err != nil {
		return "", err
	}
	var timeout string
	err = tx.QueryRowContext(ctx, "SHOW lock_timeout").Scan(&timeout)
	return timeout, err
}

// connState は、tx の外で、測る側の接続の状態を読みます。接続を 1 本に絞った環境なら、続けて読むと同じ接続です。
func (e *pgEnv) connState(ctx context.Context, t *testing.T) connState {
	t.Helper()
	var s connState
	require.NoError(t, e.sqlDB.QueryRowContext(ctx, "SELECT pg_backend_pid(), current_setting('lock_timeout')").Scan(&s.pid, &s.timeout))
	return s
}

func checkTimeoutReset(id string, seeded bool) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles(), maxConns: 1})
		if seeded {
			env.seedKey(t, keyScope, "k1")
		}
		before := env.connState(ctx, t)
		require.NotEqual(t, "200ms", before.timeout)
		var during, after string
		mark := env.tap.Mark()
		require.NoError(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
			claimed, err := boundedClaim(ctx, db, "claim/limit_wait", func(ctx context.Context) error {
				var err error
				during, err = showTimeout(ctx)
				return err
			})
			if err != nil {
				return err
			}
			assert.Equal(t, !seeded, claimed)
			after, err = showTimeout(ctx)
			return err
		}))
		w := env.tap.Since(mark)
		assertSentOrder(t, w, limitTimeout, insertKey, resetTimeout)
		state := env.connState(ctx, t)
		assert.Equal(t, before.pid, state.pid)
		recordPg(t, id, pgRecord(formGenRaw, w, map[string]any{
			"duringClaim": during, "afterClaimEqualsDefault": after == before.timeout,
			"resetStatements": len(sentEvents(w, resetTimeout)), "afterTxEqualsDefault": state.timeout == before.timeout,
		}))
	}
}

// contendClaim は、別の tx が未確定で持つキーを登録し、時間切れになるまでを測ります。
// 待った相手がその tx であることと、相手が手放した後は同じ登録が通ることも確かめます。
func contendClaim(t *testing.T) claimContention {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles(), maxConns: 1})
	testkit.HoldSuiteSerialization(t, env.admin)
	// 直列化の順番を待つ時間は、期限に含めない。
	ctx, cancel := context.WithTimeout(context.Background(), copyWait)
	defer cancel()
	holder, err := env.admin.Begin(ctx)
	require.NoError(t, err)
	defer rollbackHeld(ctx, holder)
	_, err = holder.Exec(ctx, "INSERT INTO "+env.table("idempotency_keys")+
		" (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)"+
		" VALUES ($1, 'k1', 'POST', '/samples', 'x', 'claimed', now())", keyScope)
	require.NoError(t, err)
	var holderPID int
	require.NoError(t, holder.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holderPID))

	res := claimContention{before: env.connState(ctx, t)}
	var (
		claimMark txpoc.PGTapMark
		stopWatch func() (bool, error)
	)
	attempt := func(beforeClaim func(context.Context) error) error {
		return env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
			var err error
			res.claimed, err = boundedClaim(ctx, db, "claim/limit_wait_long", beforeClaim)
			return err
		})
	}
	mark := env.tap.Mark()
	// 調べるのは tx の外なので、tx の ctx は使わない。
	res.err = attempt(func(context.Context) error {
		var err error
		stopWatch, err = env.watchWait(ctx, holderPID, res.before.pid)
		claimMark = env.tap.Mark()
		return err
	})
	require.NotNil(t, stopWatch, "%v", res.err)
	blocked, err := stopWatch()
	require.NoError(t, err)
	res.window, res.claimWindow = env.tap.Since(mark), env.tap.Since(claimMark)
	assert.False(t, res.claimed)
	assert.True(t, blocked, "登録が、キーを持つ tx を待つところを観測できなかった（結果: %v）", res.err)
	res.after = env.connState(ctx, t)

	require.NoError(t, holder.Rollback(ctx))
	require.NoError(t, attempt(func(context.Context) error { return nil }))
	assert.True(t, res.claimed)
	res.claimed = false
	return res
}

func TestPgPoCClaimTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("新しいキーを登録した後、待つ上限を既定に戻す", checkTimeoutReset("PG-L04/claimed", false))
		t.Run("既にあるキーでも、待つ上限を既定に戻す", checkTimeoutReset("PG-L04/existing", true))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間切れの tx では戻す文を送らず、tx の後の同じ接続は既定に戻る", func(t *testing.T) {
			t.Parallel()
			res := sharedClaim.measure(t)
			require.ErrorIs(t, res.err, idempotencybndry.ErrLockTimeout)
			recordPg(t, "PG-L04/timeout", pgRecord(formGenRaw, res.window, map[string]any{
				"sqlState": tapSQLState(res.window), "resetStatements": len(sentEvents(res.window, resetTimeout)),
				"afterTxEqualsDefault": res.before.timeout == res.after.timeout, "sameConnection": res.before.pid == res.after.pid,
			}))
			assert.NotEqual(t, "2s", res.before.timeout)
			assertSentOrder(t, res.window, limitTimeout, insertKey)
		})
	})
}

// headOf は、先頭の o1 を head の状態にし、o1 と同じ鍵の o2、別の鍵の o3 を続けます。
func headOf(head outboxSeed) []outboxSeed {
	head.name, head.key, head.sequence = "o1", "k1", 1
	return []outboxSeed{
		head, {name: "o2", key: "k1", sequence: 2, status: outboxPending}, {name: "o3", key: "k3", sequence: 1, status: outboxPending},
	}
}

func checkHead(id string, limit int, rows []outboxSeed) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		env.seedOutbox(ctx, t, rows...)
		claimed, w := env.claimOnce(ctx, t, limit)
		recordPg(t, id, pgRecord(formGenClause, w, map[string]any{"ids": outboxNames(claimed)}))
		// 上限で切れて o2 が出ないだけの場合と区別する。
		all, _ := env.claimOnce(ctx, t, len(rows))
		names := outboxNames(all)
		assert.Equal(t, rows[0].status != "published" && rows[0].key != "", !slices.Contains(names, "o2"))
	}
}

func TestPgPoCOutboxHead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("前の番号が送信待ちなら、前の番号だけを取る", checkHead("PG-L05/pending", 1, headOf(outboxSeed{status: outboxPending})))
		t.Run("前の番号が dead なら、同じ鍵の後の番号を取らない", checkHead("PG-L05/dead", 3, headOf(outboxSeed{status: "dead"})))
		t.Run("前の番号が次の試行を待つ間は、同じ鍵の後の番号を取らない",
			checkHead("PG-L05/backoff", 3, headOf(outboxSeed{status: outboxPending, later: true})))
		t.Run("前の番号が送信済みなら、後の番号を取る", checkHead("PG-L05/published", 3, headOf(outboxSeed{status: "published"})))
		t.Run("順序の鍵が NULL なら、前の行に関係なく取る", checkHead("PG-L05/null-key", 2, []outboxSeed{
			{name: "o1", status: outboxPending, later: true}, {name: "o2", status: outboxPending},
		}))

		t.Run("前の番号を別の tx がロックしていれば、待たずに別の鍵の行だけを取る", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedOutbox(ctx, t, headOf(outboxSeed{status: outboxPending})...)
			var one, two []string
			first := env.begin(ctx, t, nil, claimWork(&one, 1))
			first.awaitWork(t)
			mark := env.tap.Mark()
			second := env.begin(ctx, t, nil, claimWork(&two, 3))
			blocked := env.blockedBy(ctx, t, first.pid, second)
			seen := env.overlap(ctx, t, first, second)
			require.NoError(t, second.finish(t))
			w := env.tap.Since(mark)
			require.NoError(t, first.finish(t))
			require.Equal(t, []string{"o1"}, one)
			seen["ids"], seen["blocked"] = two, blocked
			recordPg(t, "PG-L05/locked", pgRecord(formGenClause, w, seen))
		})
	})
}
