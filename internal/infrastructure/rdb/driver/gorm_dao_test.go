package driver_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	sqldriver "database/sql/driver"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/sqlc/gen"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"
)

const (
	daoTestScope  = "gorm-dao-test"
	txIdentitySQL = "SELECT pg_backend_pid() AS pid, pg_current_xact_id()::text AS xact"
)

const writtenHereSQL = `SELECT count(*) FROM idempotency_keys i JOIN outbox o ON o.aggregate_id = i.idempotency_key
	WHERE i.idempotency_key = $1 AND i.xmin = o.xmin AND i.xmin = pg_current_xact_id()::xid`

// sleepingSQL は、同じ daoEnv の接続のどれかが、pg_sleep を実行中かを返します。
const sleepingSQL = `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
	WHERE application_name = current_setting('application_name') AND wait_event = 'PgSleep')`

var (
	errDiscard   = xerrors.New("discard the transaction")
	errOtherTx   = xerrors.New("the writes were not made in this transaction")
	errMovedConn = xerrors.New("the transaction moved to another connection")
)

type daoEnv struct {
	db driver.DatabaseDriver
	m  tx.Manager
}

type (
	interruptKey struct{}
	interruption func(end func(error), conn *pgx.Conn)
)

// interruptingTracer は、database/sql か橋渡しが ctx を確かめた後、pgx が送る前に確かめるより手前で、ctx に載せた関数を呼びます。
type interruptingTracer struct{}

// manualContext は、end に渡したエラーで終わる ctx です。期限切れで終わらせるときも、Deadline は期限なしを返します。
type manualContext struct {
	done chan struct{}
	err  error
}

// interruptedErrors は、割り込まれた DAO が返したエラーと、それを受けて tx.Manager が返したエラーです。
type interruptedErrors struct {
	dao, tx error
}

type txIdentity struct {
	Pid  int32
	Xact string
}

type tracedSQLKey struct{}

// sqlMarkingTracer は、QueryRecorder が受け取る ctx に SQL を載せます。接続の初期化の文も、呼び出し元の query_name を引き継ぐためです。
type sqlMarkingTracer struct{ pgx.QueryTracer }

func (t sqlMarkingTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return t.QueryTracer.TraceQueryStart(context.WithValue(ctx, tracedSQLKey{}, data.SQL), conn, data)
}

func (*manualContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*manualContext) Value(any) any               { return nil }
func (c *manualContext) Done() <-chan struct{}     { return c.done }

func (c *manualContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *manualContext) end(err error) {
	c.err = err
	close(c.done)
}

func (interruptingTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if interrupt, ok := ctx.Value(interruptKey{}).(func(string, *pgx.Conn)); ok {
		interrupt(data.SQL, conn)
	}
	return ctx
}

func (interruptingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func newDAOEnv(t *testing.T, tracer pgx.QueryTracer, edits ...func(*config.Loader)) daoEnv {
	t.Helper()

	cfg := config.MockConfigForTest(t, edits...)
	dbCfg, osCfg := config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg)
	connCfg := config.NewDBConnectionConfig(cfg)
	admin, err := driver.NewDB(dbCfg, osCfg, connCfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })

	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), admin, schema)) })
	require.NoError(t, txpoc.CreateIsolatedSchema(context.Background(), admin, schema, txpoc.CoreTables))
	restoreClaimConstraint(t, admin, schema)

	db, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{Schema: schema, ApplicationName: schema, Tracer: tracer})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return daoEnv{
		db: db,
		m:  driver.NewTransactionManager(newLender(t, db), dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t)),
	}
}

// newLender は、Manager に貸した接続を覚え、返っていなければ試験を失敗させてから返します。残すと、db を閉じる所で止まります。
func newLender(t *testing.T, db driver.DatabaseDriver) driver.DatabaseDriver {
	t.Helper()

	var (
		mu    sync.Mutex
		conns []*sql.Conn
	)
	lender := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	lender.EXPECT().Conn(gomock.Any()).DoAndReturn(func(ctx context.Context) (*sql.Conn, error) {
		conn, err := db.Conn(ctx)
		if conn != nil {
			mu.Lock()
			defer mu.Unlock()
			conns = append(conns, conn)
		}
		return conn, err
	}).AnyTimes()
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			if err := conn.Close(); !xerrors.Is(err, sql.ErrConnDone) {
				t.Errorf("借りた接続が戻らなかった: %v", err)
			}
		}
	})
	return lender
}

// restoreClaimConstraint は、古い DAO の文が名前で指す一意制約を、写した表でも元と同じ名前に戻します。
func restoreClaimConstraint(t *testing.T, admin driver.DatabaseDriver, schema string) {
	t.Helper()

	table := pgx.Identifier{schema, "idempotency_keys"}.Sanitize()
	var copied string
	require.NoError(t, admin.QueryRow(context.Background(),
		"SELECT conname FROM pg_constraint WHERE contype = 'u' AND conrelid = $1::text::regclass", table).Scan(&copied))
	_, err := admin.Exec(context.Background(), "ALTER TABLE "+table+
		" RENAME CONSTRAINT "+pgx.Identifier{copied}.Sanitize()+" TO idempotency_keys_scope_key_unique")
	require.NoError(t, err)
}

func (e daoEnv) claimWithOldDAO(ctx context.Context, key string) error {
	_, err := gen.New(driver.New(ctx, e.db)).ClaimIdempotencyKey(ctx, &gen.ClaimIdempotencyKeyParams{
		Scope: daoTestScope, IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/",
		RequestFingerprint: []byte("fingerprint"), ExpiresAt: time.Now().Add(time.Hour),
	})
	return err
}

func (e daoEnv) emitWithNewDAO(ctx context.Context, key string) error {
	o := query.Use(driver.Gorm(ctx, e.db)).Outbox
	return o.WithContext(ctx).
		Omit(o.MessageID, o.Headers, o.Status, o.Attempts, o.CreatedAt, o.NextAttemptAt).
		Create(&model.Outbox{
			AggregateType: "test", AggregateID: key, EventType: "test.v1", Payload: "{}", DeliveryChannel: "http",
		})
}

func (e daoEnv) emitted(ctx context.Context, key string) (int64, error) {
	o := query.Use(driver.Gorm(ctx, e.db)).Outbox
	return o.WithContext(ctx).Where(o.AggregateID.Eq(key)).Count()
}

func (e daoEnv) claimed(ctx context.Context, key string) (int64, error) {
	k := query.Use(driver.Gorm(ctx, e.db)).IdempotencyKey
	return k.WithContext(ctx).Where(k.Scope.Eq(daoTestScope), k.IdempotencyKey.Eq(key)).Count()
}

func (e daoEnv) writeWithBoth(ctx context.Context, key string) (txIdentity, txIdentity, error) {
	var older, newer txIdentity
	if err := e.claimWithOldDAO(ctx, key); err != nil {
		return older, newer, err
	}
	if err := e.emitWithNewDAO(ctx, key); err != nil {
		return older, newer, err
	}
	var written int
	if err := driver.New(ctx, e.db).QueryRow(ctx, writtenHereSQL, key).Scan(&written); err != nil {
		return older, newer, err
	}
	if written != 1 {
		return older, newer, errOtherTx
	}
	if err := driver.New(ctx, e.db).QueryRow(ctx, txIdentitySQL).Scan(&older.Pid, &older.Xact); err != nil {
		return older, newer, err
	}
	return older, newer, driver.Gorm(ctx, e.db).Raw(txIdentitySQL).Scan(&newer).Error
}

// holdTx は、新旧の DAO で書いた tx を release まで開いたままにし、その間に接続が替わっていないことを確かめてから outcome を返します。
func (e daoEnv) holdTx(ctx context.Context, key string, outcome error, arrive func(), release <-chan struct{}) (txIdentity, error) {
	var id txIdentity
	err := e.m.Do(ctx, func(ctx context.Context) error {
		held := driver.Gorm(ctx, e.db)
		var err error
		if _, id, err = e.writeWithBoth(ctx, key); err != nil {
			return err
		}
		arrive()
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		var after txIdentity
		if err := held.Raw(txIdentitySQL).Scan(&after).Error; err != nil {
			return err
		}
		if after != id {
			return errMovedConn
		}
		return outcome
	})
	return id, err
}

// cancelWhileSleeping は、run の pg_sleep を DB が実行していることを確かめてから ctx を取り消し、run のエラーを返します。
func (e daoEnv) cancelWhileSleeping(t *testing.T, run func(ctx context.Context, sql string) error) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, "SELECT pg_sleep(60)") }()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for sleeping := false; !sleeping; {
		select {
		case err := <-done:
			require.FailNow(t, "pg_sleep ended before it was canceled", "%v", err)
		case <-poll.C:
		}
		if err := e.db.QueryRow(ctx, sleepingSQL).Scan(&sleeping); err != nil {
			cancel()
			require.NoError(t, xerrors.Join(err, <-done))
		}
	}
	cancel()
	return <-done
}

func (e daoEnv) runInterrupted(
	t *testing.T, sql string, interrupt interruption, run func(ctx context.Context) error,
) interruptedErrors {
	t.Helper()

	request := &manualContext{done: make(chan struct{})}
	var (
		got         interruptedErrors
		interrupted []string
	)
	aliveAtSend := false
	got.tx = e.m.Do(request, func(ctx context.Context) error {
		got.dao = run(context.WithValue(ctx, interruptKey{}, func(sent string, conn *pgx.Conn) {
			interrupted = append(interrupted, sent)
			if len(interrupted) == 1 {
				aliveAtSend = ctx.Err() == nil
				interrupt(request.end, conn)
			}
		}))
		return got.dao
	})
	require.Len(t, interrupted, 1)
	require.Contains(t, interrupted[0], sql)
	require.True(t, aliveAtSend)
	return got
}

func (e daoEnv) requireRows(t *testing.T, key string, want int64) {
	t.Helper()

	claimed, err := e.claimed(context.Background(), key)
	require.NoError(t, err)
	emitted, err := e.emitted(context.Background(), key)
	require.NoError(t, err)
	assert.Equal(t, want, claimed)
	assert.Equal(t, want, emitted)
}

func requireSameClass(t *testing.T, want, older, newer error) {
	t.Helper()

	require.ErrorIs(t, pgerror.NormalizeError(older), want)
	require.ErrorIs(t, pgerror.NormalizeError(newer), want)
}

func TestGormWithSQLC(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新旧の DAO の書き込みは、同じ接続の同じ tx に入り、一緒に確定する", commitsTogether)
		t.Run("新旧の DAO の書き込みは、fn が失敗すると一緒に消える", discardsTogether)
		t.Run("並行する 2 つの tx と tx の外の問い合わせは、接続も結果も混ざらない", keepsTxsApart)
		t.Run("同じ文なら、ログの引数の数とメトリクスの query_name が pgx の API と同じになる", observesAlike)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が無いと、どちらも ErrNotFound になる", missesAlike)
		t.Run("一意制約に反すると、どちらも SQLSTATE 23505 の ErrConflict になる", conflictsAlike)
		t.Run("取り消した ctx では、どちらも ErrCanceled になり、書き込まない", refusesCanceledAlike)
		t.Run("DB が文を実行している間に取り消すと、どちらも ErrCanceled になる", cancelsAlike)
		t.Run("期限が切れると、どちらも ErrUnavailable になる", expiresAlike)
		t.Run("tx の中で文を送る直前に要求を取り消すと、どちらも ErrCanceled になり、書き込まない", cancelsBeforeSendAlike)
		t.Run("検索を送る直前に要求を取り消すと、ErrBadConn に取り消しの理由が残る", func(t *testing.T) {
			t.Parallel()
			requireCancelReasonKept(t, "SELECT", func(o *gorm.DB) error { return o.Take(&model.Outbox{}).Error })
		})
		t.Run("更新を送る直前に要求を取り消すと、ErrBadConn に取り消しの理由が残る", func(t *testing.T) {
			t.Parallel()
			requireCancelReasonKept(t, "UPDATE", func(o *gorm.DB) error {
				return o.Where("aggregate_id = ?", "a").Update("event_type", "test.v2").Error
			})
		})
		t.Run("削除を送る直前に要求を取り消すと、ErrBadConn に取り消しの理由が残る", func(t *testing.T) {
			t.Parallel()
			requireCancelReasonKept(t, "DELETE", func(o *gorm.DB) error {
				return o.Where("aggregate_id = ?", "a").Delete(&model.Outbox{}).Error
			})
		})
		t.Run("固定の SQL の読み取りを送る直前に要求を取り消すと、ErrBadConn に取り消しの理由が残る", func(t *testing.T) {
			t.Parallel()
			requireCancelReasonKept(t, "SELECT 1", func(o *gorm.DB) error {
				var n int
				return o.Raw("SELECT 1").Scan(&n).Error
			})
		})
		t.Run("固定の SQL の実行を送る直前に要求を取り消すと、ErrBadConn に取り消しの理由が残る", func(t *testing.T) {
			t.Parallel()
			requireCancelReasonKept(t, "SELECT 1", func(o *gorm.DB) error { return o.Exec("SELECT 1").Error })
		})
		t.Run("tx の中で文を送る直前に要求の期限が切れると、どちらも ErrUnavailable になり、書き込まない", expiresBeforeSendAlike)
		t.Run("tx の中で文を送る直前に接続が切れると、ctx が生きていれば ErrUnavailable になる", losesConnectionBeforeSend)
	})
}

func commitsTogether(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	var older, newer txIdentity
	require.NoError(t, env.m.Do(context.Background(), func(ctx context.Context) error {
		var err error
		older, newer, err = env.writeWithBoth(ctx, "commit")
		return err
	}))

	assert.Positive(t, older.Pid)
	assert.Equal(t, older, newer)
	env.requireRows(t, "commit", 1)
}

func discardsTogether(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	var older, newer txIdentity
	err := env.m.Do(context.Background(), func(ctx context.Context) error {
		var err error
		if older, newer, err = env.writeWithBoth(ctx, "rollback"); err != nil {
			return err
		}
		return errDiscard
	})

	require.ErrorIs(t, err, errDiscard)
	assert.Equal(t, older, newer)
	env.requireRows(t, "rollback", 0)
}

func keepsTxsApart(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var (
		wg       sync.WaitGroup
		written  sync.WaitGroup
		ids      [2]txIdentity
		errs     [2]error
		outcomes = [2]error{nil, errDiscard}
		keys     = [2]string{"concurrent-commit", "concurrent-rollback"}
		release  = make(chan struct{})
	)
	written.Add(len(keys))
	for i, key := range keys {
		wg.Go(func() {
			arrive := sync.OnceFunc(written.Done)
			defer arrive()
			ids[i], errs[i] = env.holdTx(ctx, key, outcomes[i], arrive, release)
		})
	}

	written.Wait()
	var outside txIdentity
	outsideErr := driver.Gorm(ctx, env.db).Raw(txIdentitySQL).Scan(&outside).Error
	visible, visibleErr := env.emitted(ctx, keys[0])
	close(release)
	wg.Wait()

	require.NoError(t, outsideErr)
	require.NoError(t, visibleErr)
	require.NoError(t, errs[0])
	require.ErrorIs(t, errs[1], errDiscard)
	assert.Zero(t, visible)
	assert.NotEqual(t, ids[0].Pid, ids[1].Pid)
	assert.NotContains(t, []int32{ids[0].Pid, ids[1].Pid}, outside.Pid)
	env.requireRows(t, keys[0], 1)
	env.requireRows(t, keys[1], 0)
}

func observesAlike(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.SlowQueryWarnThreshold = 0 })
	recorder := mock_driver.NewMockQueryRecorder(gomock.NewController(t))
	const sum = "SELECT $1::int + $2::int"
	var names []string
	recorder.EXPECT().Observe(gomock.Any(), gomock.Any()).AnyTimes().
		Do(func(ctx context.Context, attrs driver.QueryAttrs) {
			if ctx.Value(tracedSQLKey{}) == sum {
				names = append(names, attrs.QueryName)
			}
		})
	logger, observed := logging.NewObservedTestLogger(t)
	env := newDAOEnv(t, sqlMarkingTracer{driver.NewQueryTracer(config.NewDatabaseConfig(cfg), config.NewObservabilityConfig(cfg),
		otelpgx.NewTracer(), recorder, logger, logging.NewTestLogFieldBuilder(t))},
		func(in *config.Loader) { in.DBConnection.MaxConns = 1 })

	var older, newer, renamed int
	sumWithBoth := func(ctx context.Context) error {
		named := driver.WithQueryName(ctx, "test.sum")
		if err := driver.New(named, env.db).QueryRow(named, sum, 1, 2).Scan(&older); err != nil {
			return err
		}
		if err := driver.Gorm(named, env.db).Raw(sum, 1, 2).Scan(&newer).Error; err != nil {
			return err
		}
		return driver.Gorm(ctx, env.db).WithContext(named).Raw(sum, 1, 2).Scan(&renamed).Error
	}
	require.NoError(t, sumWithBoth(context.Background()))
	require.NoError(t, env.m.Do(context.Background(), sumWithBoth))

	assert.Equal(t, []int{3, 3, 3}, []int{older, newer, renamed})
	assert.Equal(t, slices.Repeat([]string{"test.sum"}, 6), names)
	var counts []any
	for _, entry := range observed.FilterMessage("DB query completed").All() {
		if fields := entry.ContextMap(); fields[logging.RawQueryKey] == sum {
			counts = append(counts, fields[logging.QueryArgsCountKey])
		}
	}
	assert.Equal(t, []any{int64(2), int64(2), int64(2), int64(2), int64(2), int64(2)}, counts)
}

func missesAlike(t *testing.T) {
	t.Parallel()

	env, ctx := newDAOEnv(t, nil), context.Background()
	_, older := gen.New(driver.New(ctx, env.db)).GetIdempotencyKey(ctx,
		&gen.GetIdempotencyKeyParams{Scope: daoTestScope, IdempotencyKey: "absent"})
	k := query.Use(driver.Gorm(ctx, env.db)).IdempotencyKey
	_, newer := k.WithContext(ctx).Where(k.Scope.Eq(daoTestScope), k.IdempotencyKey.Eq("absent")).Take()

	requireSameClass(t, apperror.ErrNotFound, older, newer)
}

func conflictsAlike(t *testing.T) {
	t.Parallel()

	env, ctx := newDAOEnv(t, nil), context.Background()
	require.NoError(t, env.claimWithOldDAO(ctx, "duplicate"))
	_, older := driver.New(ctx, env.db).Exec(ctx, `INSERT INTO idempotency_keys
		(scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		VALUES ($1, 'duplicate', 'POST', '/', '', 'claimed', now())`, daoTestScope)
	k := query.Use(driver.Gorm(ctx, env.db)).IdempotencyKey
	newer := k.WithContext(ctx).Omit(k.ID, k.CreatedAt).Create(&model.IdempotencyKey{
		Scope: daoTestScope, IdempotencyKey: "duplicate", RequestMethod: "POST", RequestPath: "/",
		RequestFingerprint: []byte{}, Status: "claimed", ExpiresAt: time.Now(),
	})

	requireSameClass(t, apperror.ErrConflict, older, newer)
	var olderPg, newerPg *pgconn.PgError
	require.ErrorAs(t, older, &olderPg)
	require.ErrorAs(t, newer, &newerPg)
	assert.Equal(t, "23505", olderPg.Code)
	assert.Equal(t, olderPg.Code, newerPg.Code)
}

func refusesCanceledAlike(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	requireSameClass(t, apperror.ErrCanceled, env.claimWithOldDAO(ctx, "canceled"), env.emitWithNewDAO(ctx, "canceled"))
	env.requireRows(t, "canceled", 0)
}

func cancelsAlike(t *testing.T) {
	t.Parallel()

	olderEnv, newerEnv := newDAOEnv(t, nil), newDAOEnv(t, nil)
	older := olderEnv.cancelWhileSleeping(t, func(ctx context.Context, sql string) error {
		_, err := driver.New(ctx, olderEnv.db).Exec(ctx, sql)
		return err
	})
	newer := newerEnv.cancelWhileSleeping(t, func(ctx context.Context, sql string) error {
		return driver.Gorm(ctx, newerEnv.db).Exec(sql).Error
	})

	requireSameClass(t, apperror.ErrCanceled, older, newer)
}

func expiresAlike(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	olderCtx, cancelOlder := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelOlder()
	_, older := driver.New(olderCtx, env.db).Exec(olderCtx, "SELECT pg_sleep(5)")
	newerCtx, cancelNewer := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelNewer()
	newer := driver.Gorm(newerCtx, env.db).Exec("SELECT pg_sleep(5)").Error

	requireSameClass(t, apperror.ErrUnavailable, older, newer)
}

func cancelsBeforeSendAlike(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, interruptingTracer{})
	cancelNow := func(end func(error), _ *pgx.Conn) { end(context.Canceled) }
	older := env.runInterrupted(t, "INSERT INTO", cancelNow, func(ctx context.Context) error {
		return env.claimWithOldDAO(ctx, "canceled-before-send")
	})
	newer := env.runInterrupted(t, "INSERT INTO", cancelNow, func(ctx context.Context) error {
		return env.emitWithNewDAO(ctx, "canceled-before-send")
	})

	requireSameClass(t, apperror.ErrCanceled, older.dao, newer.dao)
	require.ErrorIs(t, older.tx, apperror.ErrCanceled)
	require.ErrorIs(t, newer.tx, apperror.ErrCanceled)
	require.ErrorIs(t, newer.dao, sqldriver.ErrBadConn)
	env.requireRows(t, "canceled-before-send", 0)
}

func requireCancelReasonKept(t *testing.T, sql string, run func(outbox *gorm.DB) error) {
	t.Helper()

	env := newDAOEnv(t, interruptingTracer{})
	got := env.runInterrupted(t, sql, func(end func(error), _ *pgx.Conn) { end(context.Canceled) },
		func(ctx context.Context) error { return run(driver.Gorm(ctx, env.db).Model(&model.Outbox{})) })

	require.ErrorIs(t, got.dao, sqldriver.ErrBadConn)
	require.ErrorIs(t, got.dao, context.Canceled)
	require.ErrorIs(t, got.tx, apperror.ErrCanceled)
}

func expiresBeforeSendAlike(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, interruptingTracer{})
	expireNow := func(end func(error), _ *pgx.Conn) { end(context.DeadlineExceeded) }
	older := env.runInterrupted(t, "INSERT INTO", expireNow, func(ctx context.Context) error {
		return env.claimWithOldDAO(ctx, "expired-before-send")
	})
	newer := env.runInterrupted(t, "INSERT INTO", expireNow, func(ctx context.Context) error {
		return env.emitWithNewDAO(ctx, "expired-before-send")
	})

	requireSameClass(t, apperror.ErrUnavailable, older.dao, newer.dao)
	require.ErrorIs(t, newer.dao, sqldriver.ErrBadConn)
	require.ErrorIs(t, older.dao, context.DeadlineExceeded)
	require.ErrorIs(t, newer.dao, context.DeadlineExceeded)
	require.ErrorIs(t, older.tx, apperror.ErrUnavailable)
	require.ErrorIs(t, newer.tx, apperror.ErrUnavailable)
	require.NotErrorIs(t, older.tx, apperror.ErrCanceled)
	require.NotErrorIs(t, newer.tx, apperror.ErrCanceled)
	env.requireRows(t, "expired-before-send", 0)
}

func losesConnectionBeforeSend(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, interruptingTracer{})
	closeConn := func(_ func(error), conn *pgx.Conn) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		assert.NoError(t, conn.Close(ctx))
	}
	lost := env.runInterrupted(t, "INSERT INTO", closeConn, func(ctx context.Context) error {
		return env.emitWithNewDAO(ctx, "lost-before-send")
	})

	require.ErrorIs(t, lost.dao, sqldriver.ErrBadConn)
	require.ErrorIs(t, lost.tx, apperror.ErrUnavailable)
	require.NotErrorIs(t, lost.tx, apperror.ErrCanceled)
	env.requireRows(t, "lost-before-send", 0)
}
