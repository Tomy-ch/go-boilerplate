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

// interruptingTracer は、database/sql が ctx を確かめた後、pgx が送る前に確かめるより手前で、ctx に載せた関数を呼びます。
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

func (e daoEnv) claim(ctx context.Context, key string) error {
	k := query.Use(driver.Gorm(ctx, e.db)).IdempotencyKey
	return k.WithContext(ctx).Omit(k.ID, k.CreatedAt).Create(&model.IdempotencyKey{
		Scope: daoTestScope, IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/",
		RequestFingerprint: []byte("fingerprint"), Status: "claimed", ExpiresAt: time.Now().Add(time.Hour),
	})
}

func (e daoEnv) emit(ctx context.Context, key string) error {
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

// write は、2 つの表へ書き、GORM と *sql.Tx が見る接続と tx が同じことを確かめて、それを返します。
func (e daoEnv) write(ctx context.Context, key string) (txIdentity, error) {
	var direct, viaGorm txIdentity
	if err := e.claim(ctx, key); err != nil {
		return viaGorm, err
	}
	if err := e.emit(ctx, key); err != nil {
		return viaGorm, err
	}
	var written int
	if err := driver.Gorm(ctx, e.db).Raw(writtenHereSQL, key).Scan(&written).Error; err != nil {
		return viaGorm, err
	}
	sqlTx, ok := driver.TxFromContext(ctx)
	if !ok || written != 1 {
		return viaGorm, errOtherTx
	}
	if err := sqlTx.QueryRowContext(ctx, txIdentitySQL).Scan(&direct.Pid, &direct.Xact); err != nil {
		return viaGorm, err
	}
	if err := driver.Gorm(ctx, e.db).Raw(txIdentitySQL).Scan(&viaGorm).Error; err != nil {
		return viaGorm, err
	}
	if direct != viaGorm {
		return viaGorm, errMovedConn
	}
	return viaGorm, nil
}

// holdTx は、2 つの表へ書いた tx を release まで開いたままにし、その間に接続が替わっていないことを確かめてから outcome を返します。
func (e daoEnv) holdTx(ctx context.Context, key string, outcome error, arrive func(), release <-chan struct{}) (txIdentity, error) {
	var id txIdentity
	err := e.m.Do(ctx, func(ctx context.Context) error {
		held := driver.Gorm(ctx, e.db)
		var err error
		if id, err = e.write(ctx, key); err != nil {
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

func TestGormDAO(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つの表への書き込みは、*sql.Tx と同じ接続の同じ tx に入り、一緒に確定する", commitsTogether)
		t.Run("2 つの表への書き込みは、fn が失敗すると一緒に消える", discardsTogether)
		t.Run("並行する 2 つの tx と tx の外の問い合わせは、接続も結果も混ざらない", keepsTxsApart)
		t.Run("tx の中でも外でも、ログの引数の数とメトリクスの query_name は、渡したとおりになる", observesNameAndArgs)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が無いと ErrNotFound になる", misses)
		t.Run("一意制約に反すると、SQLSTATE 23505 の ErrConflict になる", conflicts)
		t.Run("取り消した ctx では ErrCanceled になり、書き込まない", refusesCanceled)
		t.Run("DB が文を実行している間に取り消すと ErrCanceled になる", cancelsWhileRunning)
		t.Run("期限が切れると ErrUnavailable になる", expires)
		t.Run("tx の中で文を送る直前に要求を取り消すと ErrCanceled になり、書き込まない", cancelsBeforeSend)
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
		t.Run("tx の中で文を送る直前に要求の期限が切れると ErrUnavailable になり、書き込まない", expiresBeforeSend)
		t.Run("tx の中で文を送る直前に接続が切れると、ctx が生きていれば ErrUnavailable になる", losesConnectionBeforeSend)
	})
}

func commitsTogether(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	var id txIdentity
	require.NoError(t, env.m.Do(context.Background(), func(ctx context.Context) error {
		var err error
		id, err = env.write(ctx, "commit")
		return err
	}))

	assert.Positive(t, id.Pid)
	env.requireRows(t, "commit", 1)
}

func discardsTogether(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	err := env.m.Do(context.Background(), func(ctx context.Context) error {
		if _, err := env.write(ctx, "rollback"); err != nil {
			return err
		}
		return errDiscard
	})

	require.ErrorIs(t, err, errDiscard)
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

func observesNameAndArgs(t *testing.T) {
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

	var named, renamed int
	sumTwice := func(ctx context.Context) error {
		withName := driver.WithQueryName(ctx, "test.sum")
		if err := driver.Gorm(withName, env.db).Raw(sum, 1, 2).Scan(&named).Error; err != nil {
			return err
		}
		return driver.Gorm(ctx, env.db).WithContext(withName).Raw(sum, 1, 2).Scan(&renamed).Error
	}
	require.NoError(t, sumTwice(context.Background()))
	require.NoError(t, env.m.Do(context.Background(), sumTwice))

	assert.Equal(t, []int{3, 3}, []int{named, renamed})
	assert.Equal(t, slices.Repeat([]string{"test.sum"}, 4), names)
	var counts []any
	for _, entry := range observed.FilterMessage("DB query completed").All() {
		if fields := entry.ContextMap(); fields[logging.RawQueryKey] == sum {
			counts = append(counts, fields[logging.QueryArgsCountKey])
		}
	}
	assert.Equal(t, []any{int64(2), int64(2), int64(2), int64(2)}, counts)
}

func misses(t *testing.T) {
	t.Parallel()

	env, ctx := newDAOEnv(t, nil), context.Background()
	k := query.Use(driver.Gorm(ctx, env.db)).IdempotencyKey
	_, err := k.WithContext(ctx).Where(k.Scope.Eq(daoTestScope), k.IdempotencyKey.Eq("absent")).Take()

	require.ErrorIs(t, pgerror.NormalizeError(err), apperror.ErrNotFound)
}

func conflicts(t *testing.T) {
	t.Parallel()

	env, ctx := newDAOEnv(t, nil), context.Background()
	require.NoError(t, env.claim(ctx, "duplicate"))
	err := env.claim(ctx, "duplicate")

	require.ErrorIs(t, pgerror.NormalizeError(err), apperror.ErrConflict)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23505", pgErr.Code)
}

func refusesCanceled(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.ErrorIs(t, pgerror.NormalizeError(env.claim(ctx, "canceled")), apperror.ErrCanceled)
	require.ErrorIs(t, pgerror.NormalizeError(env.emit(ctx, "canceled")), apperror.ErrCanceled)
	env.requireRows(t, "canceled", 0)
}

func cancelsWhileRunning(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	err := env.cancelWhileSleeping(t, func(ctx context.Context, sql string) error {
		return driver.Gorm(ctx, env.db).Exec(sql).Error
	})

	require.ErrorIs(t, pgerror.NormalizeError(err), apperror.ErrCanceled)
}

func expires(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := driver.Gorm(ctx, env.db).Exec("SELECT pg_sleep(5)").Error

	require.ErrorIs(t, pgerror.NormalizeError(err), apperror.ErrUnavailable)
}

func cancelsBeforeSend(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, interruptingTracer{})
	cancelNow := func(end func(error), _ *pgx.Conn) { end(context.Canceled) }
	got := env.runInterrupted(t, "INSERT INTO", cancelNow, func(ctx context.Context) error {
		return env.emit(ctx, "canceled-before-send")
	})

	require.ErrorIs(t, pgerror.NormalizeError(got.dao), apperror.ErrCanceled)
	require.ErrorIs(t, got.tx, apperror.ErrCanceled)
	require.ErrorIs(t, got.dao, sqldriver.ErrBadConn)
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

func expiresBeforeSend(t *testing.T) {
	t.Parallel()

	env := newDAOEnv(t, interruptingTracer{})
	expireNow := func(end func(error), _ *pgx.Conn) { end(context.DeadlineExceeded) }
	got := env.runInterrupted(t, "INSERT INTO", expireNow, func(ctx context.Context) error {
		return env.emit(ctx, "expired-before-send")
	})

	require.ErrorIs(t, pgerror.NormalizeError(got.dao), apperror.ErrUnavailable)
	require.ErrorIs(t, got.dao, sqldriver.ErrBadConn)
	require.ErrorIs(t, got.dao, context.DeadlineExceeded)
	require.ErrorIs(t, got.tx, apperror.ErrUnavailable)
	require.NotErrorIs(t, got.tx, apperror.ErrCanceled)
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
		return env.emit(ctx, "lost-before-send")
	})

	require.ErrorIs(t, lost.dao, sqldriver.ErrBadConn)
	require.ErrorIs(t, lost.tx, apperror.ErrUnavailable)
	require.NotErrorIs(t, lost.tx, apperror.ErrCanceled)
	env.requireRows(t, "lost-before-send", 0)
}
