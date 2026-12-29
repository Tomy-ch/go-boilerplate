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
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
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
	sleepingBackendSQL = "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep')"
	lockKeySQL         = "SELECT idempotency_key FROM idempotency_keys WHERE scope = 'test' AND idempotency_key = ? FOR UPDATE"
)

var (
	errScenario = xerrors.New("fn failed")
	errAborted  = xerrors.New("the call ended without returning")
	errOver     = xerrors.New("the scenario is over")
)

// txScenario は、中継を通る db と、通らない direct の組です。
// Manager に貸した接続と start で始めた処理を覚え、どこで失敗しても db を閉じられるようにします。
type txScenario struct {
	relay  *pgrelay.Relay
	db     driver.DatabaseDriver
	direct driver.DatabaseDriver

	running sync.WaitGroup

	mu       sync.Mutex
	releases []func()
	borrowed []*sql.Conn
	over     bool
}

type borrow func(ctx context.Context) (*sql.Conn, error)

type openDB func(edits ...func(*config.Loader)) driver.DatabaseDriver

// lockingSide は、最初の試行では、相手が自分の行をロックしたという通知を待ってから、相手の行をロックします。
// やり直しでは、相手が両方の行をロックしたという通知を待ってから始めます。待たないと、取り消しで空いた行を
// 相手より先にロックし直し、もう一度デッドロックになることがあります。
type lockingSide struct {
	own, peer, written string
	locked             chan struct{}
	peerLocked         <-chan struct{}
	lockedBoth         chan struct{}
	peerLockedBoth     <-chan struct{}
	attempts           atomic.Int32
	deadlocks          atomic.Int32
}

// interruptingArg は、文の引数に変換されるときに interrupt を実行します。
type interruptingArg struct{ interrupt func() }

// failingArg は、文の引数に変換できない値です。
type failingArg struct{}

type backendTx struct {
	PID int32
	XID string
}

func (a interruptingArg) Value() (sqldriver.Value, error) {
	a.interrupt()
	return "", nil
}

func (failingArg) Value() (sqldriver.Value, error) { return nil, errScenario }

func newTxScenario(t *testing.T, open openDB, edits ...func(*config.Loader)) *txScenario {
	t.Helper()

	upstream := config.NewDatabaseConfig(config.MockConfigForTest(t))
	relay, err := pgrelay.StartRelay(context.Background(), net.JoinHostPort(upstream.Host(), strconv.Itoa(upstream.Port())))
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
	t.Cleanup(func() { s.finalize(t) })
	// 期限のある場面の途中で、direct の接続を作らないようにする。
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	_, err = s.observe(ctx, "SELECT true")
	require.NoError(t, err)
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

func (s *txScenario) manager(t *testing.T, sleeper clock.Sleeper, edits ...func(*config.Loader)) tx.Manager {
	t.Helper()
	return newScenarioManager(t, s.lend, sleeper, edits...)
}

func newScenarioManager(t *testing.T, b borrow, sleeper clock.Sleeper, edits ...func(*config.Loader)) tx.Manager {
	t.Helper()

	db := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	db.EXPECT().Conn(gomock.Any()).DoAndReturn(b).AnyTimes()
	return driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t, edits...)), logging.NewTestLogger(t), sleeper,
	)
}

// newCountingSleeper は、待たずに返る Sleeper と、呼ばれた回数を返します。回数は、呼び出し側が試験の goroutine で確かめます。
func newCountingSleeper(t *testing.T) (clock.Sleeper, *atomic.Int32) {
	t.Helper()

	slept := &atomic.Int32{}
	sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, time.Duration) error {
		slept.Add(1)
		return nil
	}).AnyTimes()
	return sleeper, slept
}

func scenarioContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	t.Cleanup(cancel)
	return ctx, cancel
}

// lend は、db の接続を借り、後始末で返せるように覚えます。
func (s *txScenario) lend(ctx context.Context) (*sql.Conn, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		_ = conn.Close()
		return nil, errOver
	}
	s.borrowed = append(s.borrowed, conn)
	return conn, nil
}

// finalize は、製品が接続を返したかを確かめてから、残った接続を返します。先に返すと、返し忘れが隠れます。
func (s *txScenario) finalize(t *testing.T) {
	t.Helper()

	if !t.Failed() {
		ctx, cancel := context.WithTimeout(context.Background(), scenarioWatchdog)
		defer cancel()
		if err := poll(ctx, func(context.Context) (bool, error) { return s.db.Stats().AcquiredConns() == 0, nil }); err != nil {
			t.Errorf("借りた接続が戻らなかった: %v", err)
		}
	}
	s.releaseAll()
	_ = s.relay.Close()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		s.returnBorrowed()
		s.running.Wait()
	}()
	select {
	case <-ended:
	case <-time.After(scenarioWatchdog):
		t.Error("始めた処理か、借りた接続の返却が終わらなかった")
	}
}

func (s *txScenario) returnBorrowed() {
	s.mu.Lock()
	s.over = true
	borrowed := s.borrowed
	s.mu.Unlock()
	for _, conn := range borrowed {
		_ = conn.Close()
	}
}

func (s *txScenario) lent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.borrowed)
}

// start は、run の結果を渡すチャネルを返します。run が runtime.Goexit で終わったときは errAborted を渡します。
func (s *txScenario) start(run func() error) <-chan error {
	done := make(chan error, 1)
	s.running.Go(func() {
		result := errAborted
		defer func() { done <- result }()
		result = run()
	})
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
	return s.finish(t, s.start(func() error { return m.Do(ctx, fn) }))
}

func (s *txScenario) holdRequest(cmd pgrelay.Command) (<-chan struct{}, func()) {
	reached := make(chan struct{})
	gate, release := s.gate()
	s.relay.Expect(cmd, &pgrelay.Directive{Action: pgrelay.ActionHoldRequest, Reached: reached, Release: gate})
	return reached, release
}

// gate は、release を呼ぶか、場面が片付けに入ると閉じるチャネルを返します。
func (s *txScenario) gate() (chan struct{}, func()) {
	closed := make(chan struct{})
	release := sync.OnceFunc(func() { close(closed) })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases = append(s.releases, release)
	return closed, release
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

func (s *txScenario) observe(ctx context.Context, sql string, args ...any) (bool, error) {
	var got bool
	err := s.direct.QueryRow(ctx, sql, args...).Scan(&got)
	return got, err
}

func (s *txScenario) requireEventually(t *testing.T, sql string, args ...any) {
	t.Helper()
	requirePolled(t, func(ctx context.Context) (bool, error) { return s.observe(ctx, sql, args...) })
}

func (s *txScenario) count(t *testing.T, sql, key string) int {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	var n int
	require.NoError(t, s.direct.QueryRow(ctx, sql, key).Scan(&n))
	return n
}

func (s *txScenario) outboxRows(t *testing.T, key string) int {
	t.Helper()
	return s.count(t, "SELECT count(*) FROM outbox WHERE aggregate_id = $1", key)
}

func (s *txScenario) keyRows(t *testing.T, key string) int {
	t.Helper()
	return s.count(t, "SELECT count(*) FROM idempotency_keys WHERE scope = 'test' AND idempotency_key = $1", key)
}

// terminate は、pid の接続をサーバーの側から切り、サーバーから消えるまで待ちます。
func (s *txScenario) terminate(ctx context.Context, pid int32) error {
	terminated, err := s.observe(ctx, "SELECT pg_terminate_backend($1)", pid)
	if err != nil {
		return err
	}
	if !terminated {
		return xerrors.New("the backend was not terminated")
	}
	return poll(ctx, func(ctx context.Context) (bool, error) {
		return s.observe(ctx, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", pid)
	})
}

// poll は、check が真と nil を返すまで繰り返します。ctx が終わったら、最後の check のエラーも返します。
func poll(ctx context.Context, check func(ctx context.Context) (bool, error)) error {
	tick := time.NewTicker(scenarioPoll)
	defer tick.Stop()
	for {
		ok, err := check(ctx)
		if ok && err == nil {
			return nil
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return xerrors.Join(ctx.Err(), err)
		}
	}
}

func requirePolled(t *testing.T, check func(ctx context.Context) (bool, error)) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), scenarioWatchdog)
	defer cancel()
	require.NoError(t, poll(ctx, check))
}

func (l *lockingSide) run(ctx context.Context, s *txScenario) error {
	first := l.attempts.Add(1) == 1
	if !first {
		if err := await(ctx, l.peerLockedBoth); err != nil {
			return err
		}
	}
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
	if err == nil {
		close(l.lockedBoth)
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

func nestedOnSingleConnection(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"), singleConnection)
	ctx, cancel := scenarioContext(t)
	acquiring := make(chan struct{})
	announce := sync.OnceFunc(func() { close(acquiring) })
	sleeper := clocktestkit.NewNoopSleeper(t)
	holderManager := s.manager(t, sleeper)
	waiterManager := newScenarioManager(t, func(ctx context.Context) (*sql.Conn, error) {
		// 短い期限で借りられないことを、1 つ目が接続を持ったままで待たされている証拠にする。
		short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		if conn, err := s.lend(short); !xerrors.Is(err, context.DeadlineExceeded) {
			return conn, err
		}
		announce()
		return s.lend(ctx)
	}, sleeper)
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

	held := make(chan struct{})
	first := s.start(func() error {
		return nested(holderManager, "first", func(ctx context.Context) error {
			close(held)
			return await(ctx, acquiring)
		})
	})
	second := s.start(func() error {
		if err := await(ctx, held); err != nil {
			return err
		}
		return nested(waiterManager, "second", func(context.Context) error { return nil })
	})
	firstErr, secondErr := s.finish(t, first), s.finish(t, second)

	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	counts := s.relay.Counts()
	assert.Equal(t, 2, counts.Begin)
	assert.Equal(t, 2, counts.Commit)
	assert.Zero(t, counts.Rollback)
	assert.Zero(t, counts.Savepoint)
	assert.Equal(t, 1, s.outboxRows(t, "first"))
	assert.Equal(t, 1, s.outboxRows(t, "second"))
}

func canceledWhileWaitingForConnection(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiting := make(chan struct{})
	announce := sync.OnceFunc(func() { close(waiting) })
	sleeper, slept := newCountingSleeper(t)
	m := newScenarioManager(t, func(ctx context.Context) (*sql.Conn, error) {
		announce()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(scenarioWatchdog):
			return nil, errOver
		}
	}, sleeper)
	go func() {
		select {
		case <-waiting:
			cancel()
		case <-ctx.Done():
		}
	}()

	called := false
	err := m.Do(ctx, func(context.Context) error {
		called = true
		return nil
	})

	require.ErrorIs(t, err, apperror.ErrCanceled)
	assert.False(t, called)
	assert.Zero(t, slept.Load())
}

func writesOnceAfterConflict(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox", "idempotency_keys"))
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	ctx, _ := scenarioContext(t)

	attempts := 0
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		if err := s.exec(ctx, insertKeySQL, "a"); err != nil {
			return err
		}
		if err := s.exec(ctx, insertOutboxSQL, "a"); err != nil {
			return err
		}
		if attempts == 1 {
			return s.raise(ctx, "40001")
		}
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
	assert.Equal(t, int32(1), slept.Load())
	counts := s.relay.Counts()
	assert.Equal(t, 2, counts.Begin)
	assert.Equal(t, 1, counts.Rollback)
	assert.Equal(t, 1, counts.Commit)
	assert.Equal(t, 1, s.keyRows(t, "a"))
	assert.Equal(t, 1, s.outboxRows(t, "a"))
}

func nestedConflictRetriesOuter(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))
	ctx, _ := scenarioContext(t)

	outer, inner := 0, 0
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		outer++
		return m.Do(ctx, func(ctx context.Context) error {
			inner++
			if outer == 1 {
				return s.raise(ctx, "40001")
			}
			return s.exec(ctx, insertOutboxSQL, "a")
		})
	})

	require.NoError(t, err)
	assert.Equal(t, 2, outer)
	assert.Equal(t, 2, inner)
	counts := s.relay.Counts()
	assert.Equal(t, 2, counts.Begin)
	assert.Equal(t, 1, counts.Rollback)
	assert.Equal(t, 1, counts.Commit)
	assert.Equal(t, 1, s.outboxRows(t, "a"))
}

func deadlockVictimRetries(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox", "idempotency_keys"))
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))
	ctx, cancel := scenarioContext(t)
	require.NoError(t, s.do(ctx, t, m, func(ctx context.Context) error {
		return xerrors.Join(s.exec(ctx, insertKeySQL, "a"), s.exec(ctx, insertKeySQL, "b"))
	}))
	before := s.relay.Counts()
	aLocked, bLocked := make(chan struct{}), make(chan struct{})
	leftBoth, rightBoth := make(chan struct{}), make(chan struct{})
	left := &lockingSide{
		own: "a", peer: "b", written: "left", locked: aLocked, peerLocked: bLocked, lockedBoth: leftBoth, peerLockedBoth: rightBoth,
	}
	right := &lockingSide{
		own: "b", peer: "a", written: "right", locked: bLocked, peerLocked: aLocked, lockedBoth: rightBoth, peerLockedBoth: leftBoth,
	}
	run := func(side *lockingSide) <-chan error {
		return s.start(func() error {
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
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))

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
	require.ErrorIs(t, err, apperror.ErrUnavailable)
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
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))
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
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))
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
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper, func(in *config.Loader) { in.Database.TxMaxRetries = limit })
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
	assert.Equal(t, int32(limit-1), slept.Load())
	counts := s.relay.Counts()
	assert.Zero(t, counts.Commit)
	assert.Equal(t, limit, counts.Rollback)
}

func canceledWhileBackingOff(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	ctx, cancel := scenarioContext(t)
	waiting := make(chan struct{})
	announce := sync.OnceFunc(func() { close(waiting) })
	sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
	// 渡される待ち時間は jitter で 0 になり得るので、取り消されるまで終わらない長さに替える。
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ time.Duration) error {
		announce()
		return system.NewSleeper().Sleep(ctx, time.Hour)
	}).AnyTimes()
	m := s.manager(t, sleeper)

	var attempts atomic.Int32
	done := s.start(func() error {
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
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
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
	assert.Zero(t, slept.Load())
}

func swallowedFailure(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	ctx, _ := scenarioContext(t)

	attempts := 0
	var swallowed, next error
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		attempts++
		if err := s.exec(ctx, insertOutboxSQL, "a"); err != nil {
			return err
		}
		swallowed = s.raise(ctx, "23505")
		next = s.exec(ctx, "SELECT 1")
		return nil
	})

	assert.Equal(t, "23505", sqlState(swallowed))
	assert.Equal(t, "25P02", sqlState(next))
	require.ErrorIs(t, err, pgx.ErrTxCommitRollback)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Equal(t, 1, attempts)
	assert.Zero(t, slept.Load())
	assert.Equal(t, 1, s.relay.Counts().Commit)
	assert.Zero(t, s.outboxRows(t, "a"))
}

func recoveredPanicCommits(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	ctx, _ := scenarioContext(t)

	err := s.do(ctx, t, s.manager(t, clocktestkit.NewNoopSleeper(t)), func(ctx context.Context) error {
		if err := s.exec(ctx, insertOutboxSQL, "a"); err != nil {
			return err
		}
		assert.PanicsWithValue(t, "boom", func() {
			_ = s.exec(ctx, "SELECT ?::text", interruptingArg{func() { panic("boom") }})
		})
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, 1, s.relay.Counts().Commit)
	assert.Equal(t, 1, s.outboxRows(t, "a"))
}

func continuesAfterConversionError(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	ctx, _ := scenarioContext(t)

	var (
		rejected, converted error
		text                string
		before, after       backendTx
	)
	err := s.do(ctx, t, s.manager(t, clocktestkit.NewNoopSleeper(t)), func(ctx context.Context) error {
		var err error
		if before, err = s.identify(ctx); err != nil {
			return err
		}
		rejected = s.exec(ctx, "SELECT ?::text", failingArg{})
		var n int
		converted = driver.Gorm(ctx, s.db).Raw("SELECT 'x'::text").Scan(&n).Error
		if err := driver.Gorm(ctx, s.db).Raw("SELECT 'x'::text").Scan(&text).Error; err != nil {
			return err
		}
		if after, err = s.identify(ctx); err != nil {
			return err
		}
		return s.exec(ctx, insertOutboxSQL, "a")
	})

	require.ErrorIs(t, rejected, errScenario)
	require.Error(t, converted)
	require.NotErrorIs(t, converted, errScenario)
	assert.Empty(t, sqlState(converted))
	require.NoError(t, err)
	assert.Equal(t, "x", text)
	assert.Equal(t, before, after)
	assert.Equal(t, 1, s.outboxRows(t, "a"))
}

// requireRolledBackAfterInterrupt は、行を書いた後の文の引数の変換を interrupt で抜けると、その行が残らず、
// 1 本しかない接続で次の tx が動くことを確かめます。want は、Do から出てくる panic の値です。
func requireRolledBackAfterInterrupt(t *testing.T, interrupt func(), want any) {
	t.Helper()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"), singleConnection)
	ctx, _ := scenarioContext(t)
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))

	var (
		written     error
		interrupted bool
		recovered   any
	)
	_ = s.finish(t, s.start(func() error {
		defer func() { recovered = recover() }()
		return m.Do(ctx, func(ctx context.Context) error {
			written = s.exec(ctx, insertOutboxSQL, "a")
			return s.exec(ctx, "SELECT ?::text", interruptingArg{func() {
				interrupted = true
				interrupt()
			}})
		})
	}))

	require.NoError(t, written)
	require.True(t, interrupted)
	assert.Equal(t, want, recovered)
	assert.Zero(t, s.relay.Counts().Commit)
	assert.Equal(t, 1, s.relay.Counts().Rollback)
	assert.Zero(t, s.outboxRows(t, "a"))
	require.NoError(t, s.do(ctx, t, m, func(ctx context.Context) error { return s.exec(ctx, "SELECT 1") }))
}

// requireFailedWhileReading は、2 行目を作る式 second が失敗すると、受け取れた行だけで成功にせず、SQLSTATE が code のエラーを返し、
// 1 本しかない接続で次の tx が動くことを確かめます。
func requireFailedWhileReading(t *testing.T, second, code string) {
	t.Helper()

	s := newTxScenario(t, onSharedSchema(t), singleConnection)
	ctx, _ := scenarioContext(t)
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))

	// 1 行目だけを大きくして、失敗する前にサーバーから送らせる。
	// 2 行目も大きいと、その送信が詰まったときに、切断の理由が届かないことがある。
	var rows []struct{ G int }
	err := s.do(ctx, t, m, func(ctx context.Context) error {
		return driver.Gorm(ctx, s.db).Raw(`SELECT g, CASE WHEN g = 1 THEN repeat('x', 100000) END AS filler,
			CASE WHEN g = 2 THEN ` + second + ` END AS failed
			FROM generate_series(1, 3) AS g`).Scan(&rows).Error
	})

	assert.Equal(t, code, sqlState(err))
	assert.NotEmpty(t, rows)
	assert.Zero(t, s.relay.Counts().Commit)
	require.NoError(t, s.do(ctx, t, m, func(ctx context.Context) error { return s.exec(ctx, "SELECT 1") }))
}

func requireNotCommittedAfterRequestEnd(t *testing.T, cause, want error) {
	t.Helper()

	s := newTxScenario(t, onIsolatedSchema(t, "outbox"))
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	request := &manualContext{done: make(chan struct{})}
	end := sync.OnceFunc(func() { request.end(cause) })
	t.Cleanup(end)

	err := s.do(request, t, m, func(ctx context.Context) error {
		if err := s.exec(ctx, insertOutboxSQL, "a"); err != nil {
			return err
		}
		end()
		return nil
	})

	require.ErrorIs(t, err, want)
	require.ErrorIs(t, err, cause)
	require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Zero(t, slept.Load())
	assert.Zero(t, s.relay.Counts().Commit)
	assert.Equal(t, 1, s.relay.Counts().Rollback)
	assert.Zero(t, s.outboxRows(t, "a"))
}

func runningStatementCanceled(t *testing.T) {
	t.Parallel()

	s, pid := cancelRunningStatement(t, true)

	s.requireEventually(t, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep')", pid)
}

func cancelRequestNeverArrives(t *testing.T) {
	t.Parallel()

	s, pid := cancelRunningStatement(t, false)

	s.requireEventually(t, sleepingBackendSQL, pid)
}

func cancelRunningStatement(t *testing.T, forward bool) (*txScenario, int32) {
	t.Helper()

	s := newTxScenario(t, onSharedSchema(t), func(in *config.Loader) {
		// 文がサーバーの期限で終わると、取り消しが届いたかを見分けられない。
		in.Database.StatementTimeout = time.Hour
	})
	s.relay.SetForwardCancelRequests(forward)
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	ctx, cancel := scenarioContext(t)
	started := make(chan backendTx, 1)
	done := s.start(func() error {
		return m.Do(ctx, func(ctx context.Context) error {
			b, err := s.identify(ctx)
			if err != nil {
				return err
			}
			started <- b
			return s.exec(ctx, "SELECT pg_sleep(600)")
		})
	})
	b := receive(ctx, t, started)
	t.Cleanup(func() {
		if forward && !t.Failed() {
			return
		}
		// 取り消しが届かなかったときに、眠ったままの文を共有の DB に残さない。
		ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
		defer cancel()
		_, _ = s.observe(ctx,
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep'", b.PID)
	})
	s.requireEventually(t, sleepingBackendSQL, b.PID)

	cancel()
	err := s.finish(t, done)

	require.ErrorIs(t, err, apperror.ErrCanceled)
	assert.Zero(t, slept.Load())
	requirePolled(t, func(context.Context) (bool, error) { return s.relay.Counts().CancelRequests >= 1, nil })
	return s, b.PID
}

func terminatedBeforeCommit(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	ctx, _ := scenarioContext(t)
	reached, release := s.holdRequest(pgrelay.CommandCommit)
	started := make(chan backendTx, 1)
	done := s.start(func() error {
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
	assert.Zero(t, slept.Load())
	assert.Equal(t, 1, s.relay.Counts().Begin)
	s.requireEventually(t, "SELECT pg_xact_status($1::text::xid8) = 'aborted'", b.XID)
}

func rollbackNeverArrives(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	sleeper, slept := newCountingSleeper(t)
	m := s.manager(t, sleeper)
	ctx, _ := scenarioContext(t)
	reached, _ := s.holdRequest(pgrelay.CommandRollback)
	started := make(chan backendTx, 1)
	returned := make(chan time.Time, 1)
	done := s.start(func() error {
		defer func() { returned <- time.Now() }()
		return m.Do(ctx, func(ctx context.Context) error {
			b, err := s.identify(ctx)
			if err != nil {
				return err
			}
			// 自分の tx の番号をキーにして、ほかの試験のロックと重ならないようにする。
			if err := s.exec(ctx, "SELECT pg_advisory_xact_lock(1839, (pg_current_xact_id()::text::bigint % 2147483647)::int)"); err != nil {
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
	remains, err := s.observe(ctx, locked, b.PID)
	require.NoError(t, err)
	assert.True(t, remains)

	err = s.finish(t, done)

	require.ErrorIs(t, err, errScenario)
	assert.Less(t, (<-returned).Sub(held), 10*time.Second)
	assert.Zero(t, slept.Load())
	s.requireEventually(t, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", b.PID)
	s.requireEventually(t, "SELECT NOT EXISTS (SELECT 1 FROM pg_locks WHERE pid = $1)", b.PID)
}

func statementAfterBadConn(t *testing.T) {
	t.Parallel()

	s := newTxScenario(t, onSharedSchema(t))
	m := s.manager(t, clocktestkit.NewNoopSleeper(t))
	ctx, _ := scenarioContext(t)

	attempts := 0
	var before, after []pgrelay.RelayEvent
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
		s.relay.Expect(pgrelay.CommandOther, &pgrelay.Directive{Action: pgrelay.ActionForward, Reached: recorded})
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
	assert.Equal(t, 1, s.lent())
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
