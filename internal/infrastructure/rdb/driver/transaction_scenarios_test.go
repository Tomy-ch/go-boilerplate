package driver_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/clock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"
)

const (
	scenarioTimeout  = 20 * time.Second
	scenarioWatchdog = 30 * time.Second
	scenarioPoll     = 20 * time.Millisecond

	insertOutboxSQL = `INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload, delivery_channel)
		VALUES ('test', ?, 'test.v1', '{}', 'http')`
	insertKeySQL = `INSERT INTO idempotency_keys
		(scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		VALUES ('test', ?, 'POST', '/', '\x00', 'claimed', now() + interval '1 hour')`
	lockKeySQL = "SELECT idempotency_key FROM idempotency_keys WHERE scope = 'test' AND idempotency_key = ? FOR UPDATE"
)

var (
	errScenario = xerrors.New("fn failed")
	errAborted  = xerrors.New("the call ended without returning")
)

// txScenario は、中継を通る db と、通らない direct の組です。
type txScenario struct {
	relay  *txpoc.Relay
	db     driver.DatabaseDriver
	direct driver.DatabaseDriver

	mu       sync.Mutex
	releases []func()
}

type openDB func(edits ...func(*config.Loader)) driver.DatabaseDriver

// lockingSide は、自分の行をロックしてから相手の行をロックする tx です。最初の試行だけ、相手のロックを待ちます。
type lockingSide struct {
	own, peer, written string
	locked             chan struct{}
	peerLocked         <-chan struct{}
	attempts           atomic.Int32
	deadlocks          atomic.Int32
}

type backendTx struct {
	PID int32
	XID string
}

func newTxScenario(t *testing.T, open openDB, edits ...func(*config.Loader)) *txScenario {
	t.Helper()

	upstream := config.NewDatabaseConfig(config.MockConfigForTest(t))
	relay, err := txpoc.StartRelay(context.Background(), net.JoinHostPort(upstream.Host(), strconv.Itoa(upstream.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	host, portText, err := net.SplitHostPort(relay.Addr())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	s := &txScenario{relay: relay, direct: open()}
	s.db = open(append([]func(*config.Loader){func(in *config.Loader) {
		in.Database.Host, in.Database.Port = host, port
	}}, edits...)...)
	// 中継を先に閉じないと、止めたままの接続が戻らず、db を閉じられない。
	t.Cleanup(func() {
		s.releaseAll()
		_ = relay.Close()
	})
	return s
}

func onSharedSchema(t *testing.T) openDB {
	t.Helper()

	return func(edits ...func(*config.Loader)) driver.DatabaseDriver {
		return testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, edits...)
	}
}

func onIsolatedSchema(t *testing.T, tables ...string) openDB {
	t.Helper()

	schema := testkit.NewIsolatedSchema(t, tables...)
	return func(edits ...func(*config.Loader)) driver.DatabaseDriver {
		return schema.Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {}, edits...)
	}
}

func singleConnection(in *config.Loader) {
	in.DBConnection.MaxConns, in.DBConnection.MinConns = 1, 0
}

func newScenarioManager(
	t *testing.T, db driver.DatabaseDriver, sleeper clock.Sleeper, edits ...func(*config.Loader),
) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t, edits...)), logging.NewTestLogger(t), sleeper,
	)
}

func newSleeperCalled(t *testing.T, times int) clock.Sleeper {
	t.Helper()

	sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(times)
	return sleeper
}

func scenarioContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	t.Cleanup(cancel)
	return ctx, cancel
}

// start は、run の結果を渡すチャネルを返します。run が runtime.Goexit で終わったときは errAborted を渡します。
func start(run func() error) <-chan error {
	done := make(chan error, 1)
	go func() {
		result := errAborted
		defer func() { done <- result }()
		result = run()
	}()
	return done
}

// finish は、done の結果を返します。戻らなければ、中継で止めた文を流してから試験を失敗させます。
func (s *txScenario) finish(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(scenarioWatchdog):
	}
	s.releaseAll()
	select {
	case err := <-done:
		require.FailNow(t, "止めた文を流すまで戻らなかった", "%v", err)
	case <-time.After(scenarioWatchdog):
		require.FailNow(t, "止めた文を流しても戻らなかった")
	}
	return nil
}

func (s *txScenario) do(ctx context.Context, t *testing.T, m tx.Manager, fn func(ctx context.Context) error) error {
	t.Helper()
	return s.finish(t, start(func() error { return m.Do(ctx, fn) }))
}

func (s *txScenario) holdRequest(cmd txpoc.Command) (<-chan struct{}, func()) {
	reached, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	s.mu.Lock()
	s.releases = append(s.releases, release)
	s.mu.Unlock()
	s.relay.Expect(cmd, &txpoc.Directive{Action: txpoc.ActionHoldRequest, Reached: reached, Release: gate})
	return reached, release
}

func (s *txScenario) releaseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, release := range s.releases {
		release()
	}
}

func (s *txScenario) exec(ctx context.Context, sql string, args ...any) error {
	return driver.Gorm(ctx, s.db).Exec(sql, args...).Error
}

func (s *txScenario) raise(ctx context.Context, code string) error {
	return s.exec(ctx, "DO $do$ BEGIN RAISE EXCEPTION 'injected' USING ERRCODE = '"+code+"'; END $do$")
}

func (s *txScenario) identify(ctx context.Context) (backendTx, error) {
	var b backendTx
	err := driver.Gorm(ctx, s.db).Raw("SELECT pg_backend_pid(), pg_current_xact_id()::text").Row().Scan(&b.PID, &b.XID)
	return b, err
}

func (s *txScenario) lockKey(ctx context.Context, key string) error {
	var got string
	return driver.Gorm(ctx, s.db).Raw(lockKeySQL, key).Row().Scan(&got)
}

// observe は、中継を通らない接続で、真偽を返す文を実行します。
func (s *txScenario) observe(sql string, args ...any) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	var got bool
	err := s.direct.QueryRow(ctx, sql, args...).Scan(&got)
	return got, err
}

func (s *txScenario) requireEventually(t *testing.T, sql string, args ...any) {
	t.Helper()
	require.Eventually(t, func() bool {
		got, err := s.observe(sql, args...)
		return err == nil && got
	}, scenarioWatchdog, scenarioPoll)
}

func (s *txScenario) requireConnReturned(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return s.db.Stats().AcquiredConns() == 0 }, scenarioWatchdog, scenarioPoll)
}

func (s *txScenario) outboxRows(t *testing.T, key string) int {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	var n int
	require.NoError(t, s.direct.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id = $1", key).Scan(&n))
	return n
}

// terminate は、pid の接続をサーバーの側から切り、サーバーから消えるまで待ちます。
func (s *txScenario) terminate(ctx context.Context, pid int32) error {
	terminated, err := s.observe("SELECT pg_terminate_backend($1)", pid)
	if err != nil {
		return err
	}
	if !terminated {
		return xerrors.New("the backend was not terminated")
	}
	poll := time.NewTicker(scenarioPoll)
	defer poll.Stop()
	for {
		gone, err := s.observe("SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", pid)
		if err != nil || gone {
			return err
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *lockingSide) run(ctx context.Context, s *txScenario) error {
	first := l.attempts.Add(1) == 1
	if err := s.exec(ctx, insertOutboxSQL, l.written); err != nil {
		return err
	}
	if err := s.lockKey(ctx, l.own); err != nil {
		return err
	}
	if first {
		close(l.locked)
		if err := await(ctx, l.peerLocked); err != nil {
			return err
		}
	}
	err := s.lockKey(ctx, l.peer)
	if sqlState(err) == "40P01" {
		l.deadlocks.Add(1)
	}
	return err
}

func await(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if !xerrors.As(err, &pgErr) {
		return ""
	}
	return pgErr.Code
}

func whereConditions(db *gorm.DB) int {
	where, ok := db.Statement.Clauses["WHERE"].Expression.(clause.Where)
	if !ok {
		return 0
	}
	return len(where.Exprs)
}

func TestTransactionManagerScenarios(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が 1 本でも、入れ子の Do は外側の tx を使い、待っていた別の要求も成功する", nestedOnSingleConnection)
		t.Run("実際のデッドロックで取り消された側だけが tx 全体をやり直し、両方が確定する", deadlockVictimRetries)
		t.Run("使っている間に接続を切られても、次の要求は新しい接続で成功する", nextRequestAfterTermination)
		t.Run("試行のたびに取り出した *gorm.DB には、前の試行の条件が残らない", conditionsDoNotAccumulate)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった tx の中で得たものを使っても、文を送らず ErrTxDone を返す", handlesAfterEnd)
		t.Run("fn の文が毎回 serialization_failure なら、設定した上限で止める", retriesUpToLimit)
		t.Run("再試行を待つ間に取り消されたら、次の試行をせず元の失敗を返す", canceledWhileBackingOff)
		t.Run("fn の文が lock_not_available なら、再試行せず ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "55P03", apperror.ErrUnavailable)
		})
		t.Run("fn の文が query_canceled なら、再試行せず ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "57014", apperror.ErrUnavailable)
		})
		t.Run("fn の文が unique_violation なら、再試行せず ErrConflict を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "23505", apperror.ErrConflict)
		})
		t.Run("失敗した文のエラーを fn が捨てても、成功にせず、書いた行を残さない", swallowedFailure)
		t.Run("fn の間に取り消されたら、COMMIT を送らずロールバックする", canceledInFn)
		t.Run("実行中の文は、要求が取り消されるとサーバーでも止まる", runningStatementCanceled)
		t.Run("COMMIT が届く前にサーバーが接続を終わらせたら、再試行せず結果不明を返す", terminatedBeforeCommit)
		t.Run("ROLLBACK が届かなければ、期限で fn のエラーを返し、接続を切って tx とロックを終わらせる", rollbackNeverArrives)
		t.Run("切れた接続に続けて送った文は、サーバーへ送られず、別の接続でもやり直されない", statementAfterBadConn)
	})
}

func nestedOnSingleConnection(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"), singleConnection)
	ctx, cancel := scenarioContext(t)
	acquiring := make(chan struct{})
	waiter := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	waiter.EXPECT().Conn(gomock.Any()).DoAndReturn(func(ctx context.Context) (*sql.Conn, error) {
		close(acquiring)
		return s.db.Conn(ctx)
	})
	sleeper := clocktestkit.NewNoopSleeper(t)
	holderManager, waiterManager := newScenarioManager(t, s.db, sleeper), newScenarioManager(t, waiter, sleeper)
	nested := func(m tx.Manager, key string, entered func(ctx context.Context) error) error {
		err := m.Do(ctx, func(ctx context.Context) error {
			outer, _ := driver.TxFromContext(ctx)
			if err := entered(ctx); err != nil {
				return err
			}
			return m.Do(ctx, func(ctx context.Context) error {
				inner, ok := driver.TxFromContext(ctx)
				assert.True(t, ok)
				assert.Same(t, outer, inner)
				return s.exec(ctx, insertOutboxSQL, key)
			})
		})
		if err != nil {
			cancel()
		}
		return err
	}
	waited := s.db.Stats().EmptyAcquireCount()

	held := make(chan struct{})
	first := start(func() error {
		return nested(holderManager, "first", func(ctx context.Context) error {
			close(held)
			return await(ctx, acquiring)
		})
	})
	second := start(func() error {
		if err := await(ctx, held); err != nil {
			return err
		}
		return nested(waiterManager, "second", func(context.Context) error { return nil })
	})
	firstErr, secondErr := s.finish(t, first), s.finish(t, second)

	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	assert.Equal(t, int64(1), s.db.Stats().EmptyAcquireCount()-waited)
	counts := s.relay.Counts()
	assert.Equal(t, 2, counts.Begin)
	assert.Equal(t, 2, counts.Commit)
	assert.Zero(t, counts.Rollback)
	assert.Zero(t, counts.Savepoint)
	assert.Equal(t, 1, s.outboxRows(t, "first"))
	assert.Equal(t, 1, s.outboxRows(t, "second"))
	s.requireConnReturned(t)
}

func deadlockVictimRetries(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox", "idempotency_keys"))
	m := newScenarioManager(t, s.db, clocktestkit.NewNoopSleeper(t))
	ctx, cancel := scenarioContext(t)
	require.NoError(t, s.do(ctx, t, m, func(ctx context.Context) error {
		return xerrors.Join(s.exec(ctx, insertKeySQL, "a"), s.exec(ctx, insertKeySQL, "b"))
	}))
	before := s.relay.Counts()
	aLocked, bLocked := make(chan struct{}), make(chan struct{})
	left := &lockingSide{own: "a", peer: "b", written: "left", locked: aLocked, peerLocked: bLocked}
	right := &lockingSide{own: "b", peer: "a", written: "right", locked: bLocked, peerLocked: aLocked}
	run := func(side *lockingSide) <-chan error {
		return start(func() error {
			err := m.Do(ctx, func(ctx context.Context) error { return side.run(ctx, s) })
			if err != nil {
				cancel()
			}
			return err
		})
	}

	leftDone, rightDone := run(left), run(right)
	leftErr, rightErr := s.finish(t, leftDone), s.finish(t, rightDone)

	require.NoError(t, leftErr)
	require.NoError(t, rightErr)
	assert.Equal(t, int32(1), left.deadlocks.Load()+right.deadlocks.Load())
	assert.Equal(t, int32(3), left.attempts.Load()+right.attempts.Load())
	counts := s.relay.Counts()
	assert.Equal(t, 2, counts.Commit-before.Commit)
	assert.Equal(t, 1, counts.Rollback-before.Rollback)
	assert.Equal(t, 1, s.outboxRows(t, "left"))
	assert.Equal(t, 1, s.outboxRows(t, "right"))
}

func nextRequestAfterTermination(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t), singleConnection)
	ctx, _ := scenarioContext(t)
	var borrowed []*sql.Conn
	// 返し忘れた接続が残ると、db を閉じる所で止まる。
	t.Cleanup(func() {
		for _, conn := range borrowed {
			_ = conn.Close()
		}
	})
	lender := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	lender.EXPECT().Conn(gomock.Any()).DoAndReturn(func(ctx context.Context) (*sql.Conn, error) {
		conn, err := s.db.Conn(ctx)
		if conn != nil {
			borrowed = append(borrowed, conn)
		}
		return conn, err
	}).Times(2)
	m := newScenarioManager(t, lender, clocktestkit.NewNoopSleeper(t))

	var terminated, next backendTx
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		var err error
		if terminated, err = s.identify(ctx); err != nil {
			return err
		}
		if err := s.terminate(ctx, terminated.PID); err != nil {
			return err
		}
		return s.exec(ctx, "SELECT 1")
	})
	require.Equal(t, "57P01", sqlState(err))
	err = s.do(ctx, t, m, func(ctx context.Context) error {
		var err error
		next, err = s.identify(ctx)
		return err
	})

	require.NoError(t, err)
	assert.NotZero(t, next.PID)
	assert.NotEqual(t, terminated.PID, next.PID)
}

func conditionsDoNotAccumulate(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	m := newScenarioManager(t, s.db, clocktestkit.NewNoopSleeper(t))
	ctx, _ := scenarioContext(t)

	var (
		chain         *gorm.DB
		fresh, reused []int
		reusedErr     error
	)
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		if chain == nil {
			chain = driver.Gorm(ctx, s.db).Table("outbox")
		}
		chain = chain.Where("aggregate_id = ?", "a")
		reused = append(reused, whereConditions(chain))
		db := driver.Gorm(ctx, s.db).Table("outbox").Where("aggregate_id = ?", "a")
		fresh = append(fresh, whereConditions(db))
		var n int64
		if err := db.Count(&n).Error; err != nil {
			return err
		}
		if len(fresh) == 1 {
			return s.raise(ctx, "40001")
		}
		reusedErr = chain.Count(&n).Error
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, []int{1, 1}, fresh)
	assert.Equal(t, []int{1, 2}, reused)
	require.ErrorIs(t, reusedErr, sql.ErrTxDone)
}

func handlesAfterEnd(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	m := newScenarioManager(t, s.db, clocktestkit.NewNoopSleeper(t))
	ctx, _ := scenarioContext(t)
	var (
		heldTx *sql.Tx
		heldDB *gorm.DB
	)
	require.NoError(t, s.do(ctx, t, m, func(ctx context.Context) error {
		heldTx, _ = driver.TxFromContext(ctx)
		heldDB = driver.Gorm(ctx, s.db)
		return nil
	}))
	require.NotNil(t, heldTx)
	before := s.relay.Events()

	_, txErr := heldTx.ExecContext(ctx, "INSERT INTO outbox DEFAULT VALUES")
	gormErr := heldDB.Exec(insertOutboxSQL, "gorm").Error
	o := query.Use(heldDB).Outbox
	daoErr := o.WithContext(ctx).
		Omit(o.MessageID, o.Headers, o.Status, o.Attempts, o.CreatedAt, o.NextAttemptAt).
		Create(&model.Outbox{
			AggregateType: "test", AggregateID: "dao", EventType: "test.v1", Payload: "{}", DeliveryChannel: "http",
		})

	require.ErrorIs(t, txErr, sql.ErrTxDone)
	require.ErrorIs(t, gormErr, sql.ErrTxDone)
	require.ErrorIs(t, daoErr, sql.ErrTxDone)
	assert.Equal(t, before, s.relay.Events())
	assert.Zero(t, s.outboxRows(t, "gorm"))
	assert.Zero(t, s.outboxRows(t, "dao"))
}

func retriesUpToLimit(t *testing.T) {
	t.Parallel()

	const limit = 4
	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, limit-1), func(in *config.Loader) { in.Database.TxMaxRetries = limit })
	ctx, _ := scenarioContext(t)

	attempts := 0
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		return s.raise(ctx, "40001")
	})

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Equal(t, "40001", sqlState(err))
	assert.Equal(t, limit, attempts)
	counts := s.relay.Counts()
	assert.Zero(t, counts.Commit)
	assert.Equal(t, limit, counts.Rollback)
}

func canceledWhileBackingOff(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	ctx, cancel := scenarioContext(t)
	waiting := make(chan struct{})
	sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
	// 渡される待ち時間は jitter で 0 になり得るので、取り消されるまで終わらない長さに替える。
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ time.Duration) error {
		close(waiting)
		return system.NewSleeper().Sleep(ctx, time.Hour)
	}).Times(1)
	m := newScenarioManager(t, s.db, sleeper)

	var attempts atomic.Int32
	done := start(func() error {
		return m.Do(ctx, func(ctx context.Context) error {
			attempts.Add(1)
			return s.raise(ctx, "40001")
		})
	})
	require.NoError(t, await(ctx, waiting))
	cancel()
	err := s.finish(t, done)

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Equal(t, "40001", sqlState(err))
	assert.Equal(t, int32(1), attempts.Load())
}

func requireNotRetried(t *testing.T, code string, want error) {
	t.Helper()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, _ := scenarioContext(t)

	attempts := 0
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		return s.raise(ctx, code)
	})

	require.ErrorIs(t, err, want)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Equal(t, code, sqlState(err))
	assert.Equal(t, 1, attempts)
}

func swallowedFailure(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, _ := scenarioContext(t)

	attempts := 0
	var swallowed error
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		if err := s.exec(ctx, insertOutboxSQL, "a"); err != nil {
			return err
		}
		swallowed = s.raise(ctx, "23505")
		return nil
	})

	assert.Equal(t, "23505", sqlState(swallowed))
	require.ErrorIs(t, err, pgx.ErrTxCommitRollback)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, 1, s.relay.Counts().Commit)
	assert.Zero(t, s.outboxRows(t, "a"))
}

func canceledInFn(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, cancel := scenarioContext(t)

	var b backendTx
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		var err error
		b, err = s.identify(ctx)
		cancel()
		return err
	})

	require.ErrorIs(t, err, apperror.ErrCanceled)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Zero(t, s.relay.Counts().Commit)
	assert.Equal(t, 1, s.relay.Counts().Rollback)
	s.requireEventually(t, "SELECT pg_xact_status($1::text::xid8) = 'aborted'", b.XID)
}

func runningStatementCanceled(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, cancel := scenarioContext(t)
	started := make(chan backendTx, 1)
	done := start(func() error {
		return m.Do(ctx, func(ctx context.Context) error {
			b, err := s.identify(ctx)
			if err != nil {
				return err
			}
			started <- b
			return s.exec(ctx, "SELECT pg_sleep(60)")
		})
	})
	b := receive(ctx, t, started)
	const sleeping = "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep')"
	s.requireEventually(t, sleeping, b.PID)

	cancel()
	err := s.finish(t, done)

	require.ErrorIs(t, err, apperror.ErrCanceled)
	require.Eventually(t, func() bool { return s.relay.Counts().CancelRequests >= 1 }, scenarioWatchdog, scenarioPoll)
	s.requireEventually(t, "SELECT NOT ("+sleeping[len("SELECT "):]+")", b.PID)
	s.requireConnReturned(t)
}

func terminatedBeforeCommit(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, _ := scenarioContext(t)
	reached, release := s.holdRequest(txpoc.CommandCommit)
	started := make(chan backendTx, 1)
	done := start(func() error {
		return m.Do(ctx, func(ctx context.Context) error {
			b, err := s.identify(ctx)
			started <- b
			return err
		})
	})
	require.NoError(t, await(ctx, reached))
	b := receive(ctx, t, started)
	require.NoError(t, s.terminate(ctx, b.PID))
	release()
	err := s.finish(t, done)

	require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.False(t, apperror.IsAppError(err))
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "FATAL", pgErr.SeverityUnlocalized)
	assert.Equal(t, "57P01", pgErr.Code)
	assert.Equal(t, 1, s.relay.Counts().Begin)
	s.requireEventually(t, "SELECT pg_xact_status($1::text::xid8) = 'aborted'", b.XID)
}

func rollbackNeverArrives(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, newSleeperCalled(t, 0))
	ctx, _ := scenarioContext(t)
	reached, _ := s.holdRequest(txpoc.CommandRollback)
	started := make(chan backendTx, 1)
	done := start(func() error {
		return m.Do(ctx, func(ctx context.Context) error {
			b, err := s.identify(ctx)
			if err != nil {
				return err
			}
			// 自分の tx の番号をキーにして、ほかの試験のロックと重ならないようにする。
			if err := s.exec(ctx, "SELECT pg_advisory_xact_lock(pg_current_xact_id()::text::bigint)"); err != nil {
				return err
			}
			started <- b
			return errScenario
		})
	})
	b := receive(ctx, t, started)
	require.NoError(t, await(ctx, reached))
	held := time.Now()
	const locked = "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid = $1 AND locktype = 'advisory' AND granted)"
	remains, err := s.observe(locked, b.PID)
	require.NoError(t, err)
	assert.True(t, remains)

	err = s.finish(t, done)

	require.ErrorIs(t, err, errScenario)
	assert.Less(t, time.Since(held), 10*time.Second)
	s.requireEventually(t, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", b.PID)
	s.requireEventually(t, "SELECT NOT EXISTS (SELECT 1 FROM pg_locks WHERE pid = $1)", b.PID)
	s.requireConnReturned(t)
}

func statementAfterBadConn(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := newScenarioManager(t, s.db, clocktestkit.NewNoopSleeper(t))
	ctx, _ := scenarioContext(t)

	attempts := 0
	var before, after []txpoc.RelayEvent
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		b, err := s.identify(ctx)
		if err != nil {
			return err
		}
		if err := s.terminate(ctx, b.PID); err != nil {
			return err
		}
		recorded := make(chan struct{})
		s.relay.Expect(txpoc.CommandOther, &txpoc.Directive{Action: txpoc.ActionForward, Reached: recorded})
		if err := s.exec(ctx, "SELECT 1"); err == nil {
			return xerrors.New("the statement succeeded on a terminated connection")
		}
		if err := await(ctx, recorded); err != nil {
			return err
		}
		before = s.relay.Events()
		err = s.exec(ctx, "SELECT 2")
		after = s.relay.Events()
		return err
	})

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	require.ErrorIs(t, err, sqldriver.ErrBadConn)
	assert.NotEmpty(t, before)
	assert.Equal(t, before, after)
	assert.Equal(t, 1, attempts)
}

func receive(ctx context.Context, t *testing.T, ch <-chan backendTx) backendTx {
	t.Helper()

	select {
	case b := <-ch:
		return b
	case <-ctx.Done():
		require.FailNow(t, "tx の中まで進まなかった")
		return backendTx{}
	}
}
