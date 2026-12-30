package driver

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/xerrors"
)

const (
	beginDeadline = 5 * time.Second
	expiringSoon  = 100 * time.Millisecond
)

type stubTx struct {
	commitErr   error
	rollbackErr error
	// wait が nil でなければ、Commit と Rollback は、閉じるまで待ってから返ります。
	wait <-chan struct{}

	commits   int
	rollbacks int
}

// stubDriver は、Conn の結果を注入します。生成 mock は driver を import するので、内部テストから使うと循環します。
type stubDriver struct {
	DatabaseDriver

	conn    *sql.Conn
	connErr error
}

// relayedTx は、tx の制御の文を中継で数え、止められる接続と、それを使う txManager です。
type relayedTx struct {
	db    DatabaseDriver
	relay *pgrelay.Relay
	m     *txManager
	// logged は、txManager が残したログのフィールドに、文を "msg" として足して返します。
	logged func() []map[string]any
	ended  *endedQueries

	mu       sync.Mutex
	releases []func()
}

// endedQueries は、終わった文ごとに、クエリメトリクスに渡った値を残します。
type endedQueries struct {
	mu    sync.Mutex
	attrs []QueryAttrs
}

// borrowCounter は、refuse を有効にした後の、pool から借りようとした回数を数え、その 1 回目だけを拒みます。
type borrowCounter struct {
	refuse   atomic.Bool
	borrowed atomic.Int32
	refused  atomic.Int32
}

// lentConns は、Conn を呼ばれた回数と、貸した接続を覚えます。
type lentConns struct {
	DatabaseDriver

	calls int
	conns []*sql.Conn
}

// unsentError は、送る前に失敗したと分かるエラーです。
type unsentError struct{ cause error }

// expiringContext は、いつ聞かれても expiringSoon の後を期限として答え、done が閉じると期限切れになる ctx です。
// 期限を固定すると、遅い環境では、確かめたい所へ進む前に過ぎます。
type expiringContext struct{ done chan struct{} }

// endedContext は、終わったのに AfterFunc へまだ伝わっていない時点の要求の ctx です。
type endedContext struct{}

// closedConnError は、pgx が閉じた接続で返すエラーと同じく、pgconn.SafeToRetry に「SQL を送っていない」と答えます。
type closedConnError struct{}

func (endedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (endedContext) Done() <-chan struct{}       { return nil }
func (endedContext) Err() error                  { return context.DeadlineExceeded }
func (endedContext) Value(any) any               { return nil }

func (expiringContext) Deadline() (time.Time, bool) { return time.Now().Add(expiringSoon), true }
func (c expiringContext) Done() <-chan struct{}     { return c.done }
func (expiringContext) Value(any) any               { return nil }

func (c expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *borrowCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (c *borrowCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (c *borrowCounter) TraceAcquireStart(
	ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData,
) context.Context {
	if c.refuse.Load() {
		c.borrowed.Add(1)
	}
	return ctx
}

func (c *borrowCounter) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
}

func (c *borrowCounter) prepare(context.Context, *pgx.Conn) (bool, error) {
	if c.refuse.Load() && c.refused.CompareAndSwap(0, 1) {
		return false, sqldriver.ErrBadConn
	}
	return true, nil
}

func (l *lentConns) Conn(ctx context.Context) (*sql.Conn, error) {
	l.calls++
	conn, err := l.DatabaseDriver.Conn(ctx)
	if conn != nil {
		l.conns = append(l.conns, conn)
	}
	return conn, err
}

func (e unsentError) Error() string     { return "unsent: " + e.cause.Error() }
func (e unsentError) Unwrap() error     { return e.cause }
func (e unsentError) SafeToRetry() bool { return true }

func (s *stubTx) Commit() error {
	s.commits++
	if s.wait != nil {
		<-s.wait
	}
	return s.commitErr
}

func (s *stubTx) Rollback() error {
	s.rollbacks++
	if s.wait != nil {
		<-s.wait
	}
	return s.rollbackErr
}

func (e *endedQueries) Observe(_ context.Context, attrs QueryAttrs) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.attrs = append(e.attrs, attrs)
}

func (e *endedQueries) errorClassOf(operation string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, a := range e.attrs {
		if a.Operation == operation {
			return a.ErrorClass
		}
	}
	return "not recorded"
}

func (s *stubDriver) Conn(context.Context) (*sql.Conn, error) { return s.conn, s.connErr }

func newRelayedTx(t *testing.T) *relayedTx {
	t.Helper()

	direct := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" }))
	relay, err := pgrelay.StartRelay(context.Background(), net.JoinHostPort(direct.Host(), strconv.Itoa(direct.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	host, port, err := net.SplitHostPort(relay.Addr())
	require.NoError(t, err)
	relayPort, err := strconv.Atoi(port)
	require.NoError(t, err)

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.Host, in.Database.Port = host, relayPort
	})
	dbCfg := config.NewDatabaseConfig(cfg)
	ended := &endedQueries{}
	tracer := NewQueryTracer(dbCfg, config.NewObservabilityConfig(cfg), otelpgx.NewTracer(), ended,
		logging.NewTestLogger(t), logging.NewTestLogFieldBuilder(t))
	db, err := NewTracedDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = relay.Close()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			_ = db.Close()
		}()
		select {
		case <-closed:
		case <-time.After(30 * time.Second):
			t.Error("借りた接続が戻らず、pool を閉じられなかった")
		}
	})

	logger, logs := logging.NewObservedTestLogger(t)
	m, ok := NewTransactionManager(db, dbCfg, logger, clocktestkit.NewNoopSleeper(t)).(*txManager)
	require.True(t, ok)
	logged := func() []map[string]any {
		entries := logs.All()
		got := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			fields := e.ContextMap()
			fields["msg"] = e.Message
			got = append(got, fields)
		}
		return got
	}
	return &relayedTx{db: db, relay: relay, m: m, logged: logged, ended: ended}
}

// hold は、次の cmd の応答を release まで止めます。返した held は、サーバーの応答を止めると閉じます。
func (r *relayedTx) hold(t *testing.T, cmd pgrelay.Command) (<-chan struct{}, func()) {
	t.Helper()

	held, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	r.mu.Lock()
	r.releases = append(r.releases, release)
	r.mu.Unlock()
	r.relay.Expect(cmd, &pgrelay.Directive{Action: pgrelay.ActionHoldResponse, Held: held, Release: gate})
	return held, release
}

// after は、ch が閉じるか試験が終わるまで待ち、ch の側で起きたときに run を呼びます。
func after(t *testing.T, ch <-chan struct{}, run func()) {
	t.Helper()

	ended := t.Context().Done()
	go func() {
		select {
		case <-ch:
			run()
		case <-ended:
		}
	}()
}

// bounded は、run の結果を返します。戻らなければ、止めている応答を全部流してから試験を失敗させます。
func (r *relayedTx) bounded(t *testing.T, run func() error) error {
	t.Helper()

	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		r.releaseAll()
		select {
		case err := <-done:
			t.Fatalf("止めた応答を流すまで戻らなかった: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("止めた応答を流しても戻らなかった")
		}
		return nil
	}
}

func (r *relayedTx) releaseAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, release := range r.releases {
		release()
	}
}

// requireConnReturned は、接続が戻るのを待ちます。応答が無いままなら、pgx が後始末を打ち切るまで最大 15 秒かかります。
func (r *relayedTx) requireConnReturned(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return r.db.Stats().AcquiredConns() == 0 }, 30*time.Second, 10*time.Millisecond)
}

func requirePgCode(t *testing.T, err error, code string) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, code, pgErr.Code)
}

func (closedConnError) Error() string     { return pgconn.ErrConnClosed.Error() }
func (closedConnError) Unwrap() error     { return pgconn.ErrConnClosed }
func (closedConnError) SafeToRetry() bool { return true }

func currentXID(ctx context.Context, t *testing.T, db DatabaseDriver) string {
	t.Helper()
	var xid string
	require.NoError(t, Gorm(ctx, db).Raw("SELECT pg_current_xact_id()::text").Scan(&xid).Error)
	return xid
}

func requireXactStatus(t *testing.T, want, xid string) {
	t.Helper()
	db := sharedTestDriver(t)
	require.Eventually(t, func() bool {
		var got string
		err := db.QueryRow(context.Background(), "SELECT pg_xact_status($1::text::xid8)", xid).Scan(&got)
		return err == nil && got == want
	}, 10*time.Second, 20*time.Millisecond)
}

func requireHeld(t *testing.T, held <-chan struct{}) {
	t.Helper()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("応答を止める所まで進まなかった")
	}
}

func TestNewTransactionManager(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)
	testLogger := logging.NewTestLogger(t)

	db, err := NewDB(dbCfg, osCfg, dbConnCfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定値からリトライ上限とbackoffが構成される", func(t *testing.T) {
			t.Parallel()

			manager := NewTransactionManager(db, dbCfg, testLogger, system.NewSleeper())
			require.NotNil(t, manager)

			txm, ok := manager.(*txManager)
			require.True(t, ok)
			assert.Equal(t, dbCfg.TxMaxRetries(), txm.maxAttempts)
			assert.Equal(t, dbCfg.TxRetryBaseBackoff(), txm.backoff.Initial)
			assert.Equal(t, dbCfg.TxRetryMaxBackoff(), txm.backoff.Max)
		})

		t.Run("設定値が0以下の場合は既定値へフォールバックする", func(t *testing.T) {
			t.Parallel()

			manager := NewTransactionManager(db, config.DatabaseConfig{}, testLogger, system.NewSleeper())
			require.NotNil(t, manager)

			txm, ok := manager.(*txManager)
			require.True(t, ok)
			assert.Equal(t, defaultTxMaxAttempts, txm.maxAttempts)
			assert.Equal(t, defaultTxBackoffInitial, txm.backoff.Initial)
			assert.Equal(t, defaultTxBackoffMax, txm.backoff.Max)
			assert.Equal(t, defaultCommitTimeout, txm.commitTimeout)
			assert.Equal(t, defaultCleanupTimeout, txm.cleanupTimeout)
		})

		t.Run("リトライ上限が負の場合も既定値へフォールバックする", func(t *testing.T) {
			t.Parallel()

			negative := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.TxMaxRetries = -1
			}))
			txm, ok := NewTransactionManager(db, negative, testLogger, system.NewSleeper()).(*txManager)
			require.True(t, ok)
			assert.Equal(t, defaultTxMaxAttempts, txm.maxAttempts)
		})

		t.Run("初期待機と待機上限が負の場合も既定値へフォールバックする", func(t *testing.T) {
			t.Parallel()

			negative := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.TxRetryBaseBackoff, in.Database.TxRetryMaxBackoff = -time.Second, -time.Second
			}))
			txm, ok := NewTransactionManager(db, negative, testLogger, system.NewSleeper()).(*txManager)
			require.True(t, ok)
			assert.Equal(t, defaultTxBackoffInitial, txm.backoff.Initial)
			assert.Equal(t, defaultTxBackoffMax, txm.backoff.Max)
		})
	})
}

func Test_normalizeTxResult(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilはnilを返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, normalizeTxResult(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PgErrorはapperrorへ正規化される", func(t *testing.T) {
			t.Parallel()
			got := normalizeTxResult(&pgconn.PgError{Code: "23505"})
			require.ErrorIs(t, got, apperror.ErrConflict)
		})

		t.Run("接続不可エラー(08xxx)はapperrorへ正規化される", func(t *testing.T) {
			t.Parallel()
			got := normalizeTxResult(&pgconn.PgError{Code: "08006"})
			require.ErrorIs(t, got, apperror.ErrUnavailable)
		})

		t.Run("context.Canceledはapperrorへ正規化される", func(t *testing.T) {
			t.Parallel()
			got := normalizeTxResult(context.Canceled)
			require.ErrorIs(t, got, apperror.ErrCanceled)
		})

		t.Run("context.DeadlineExceededはapperrorへ正規化される", func(t *testing.T) {
			t.Parallel()
			got := normalizeTxResult(context.DeadlineExceeded)
			require.ErrorIs(t, got, apperror.ErrUnavailable)
		})

		t.Run("サーバの停止(57P01)はErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, normalizeTxResult(&pgconn.PgError{Code: "57P01"}), apperror.ErrUnavailable)
		})

		t.Run("サーバが閉じた接続の読み取りはErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, normalizeTxResult(io.ErrUnexpectedEOF), apperror.ErrUnavailable)
		})

		t.Run("送る前に分かった閉じた接続はErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, normalizeTxResult(closedConnError{}), apperror.ErrUnavailable)
		})

		t.Run("COMMITの結果不明は、原因がサーバの停止(57P01)でもErrUnavailableにしない", func(t *testing.T) {
			t.Parallel()
			err := xerrors.Join(apperror.ErrOutcomeUnknown, pgerror.SafeError(&pgconn.PgError{Severity: "FATAL", Code: "57P01"}))
			got := normalizeTxResult(err)
			require.ErrorIs(t, got, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, got, apperror.ErrUnavailable)
		})

		t.Run("COMMITの結果不明は、原因がサーバが閉じた接続の読み取りでもErrUnavailableにしない", func(t *testing.T) {
			t.Parallel()
			err := xerrors.Join(apperror.ErrOutcomeUnknown, pgerror.SafeError(io.ErrUnexpectedEOF))
			got := normalizeTxResult(err)
			require.ErrorIs(t, got, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, got, apperror.ErrUnavailable)
		})

		t.Run("分類済みのエラーは、原因がio.ErrUnexpectedEOFでも分類を変えない", func(t *testing.T) {
			t.Parallel()
			got := normalizeTxResult(xerrors.Join(apperror.ErrInternal, io.ErrUnexpectedEOF))
			require.ErrorIs(t, got, apperror.ErrInternal)
			require.NotErrorIs(t, got, apperror.ErrUnavailable)
		})

		t.Run("fnが返した非DBエラーは正規化せず素通しする", func(t *testing.T) {
			t.Parallel()
			appErr := xerrors.Wrap(apperror.ErrValidation, "boom")
			got := normalizeTxResult(appErr)
			require.ErrorIs(t, got, apperror.ErrValidation)
		})
	})
}

func Test_isRetryableAttempt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("serialization_failure は再試行する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isRetryableAttempt(&pgconn.PgError{Code: "40001"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結果不明は、原因が serialization_failure でも再試行しない", func(t *testing.T) {
			t.Parallel()
			err := xerrors.Join(apperror.ErrOutcomeUnknown, &pgconn.PgError{Code: "40001"})
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("unique_violation は再試行しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isRetryableAttempt(&pgconn.PgError{Code: "23505"}))
		})
	})
}

func Test_txManager_doOnce(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fn が成功した場合はコミットし tx を ctx へ載せる", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			var hasTx bool
			var xid string
			err := r.m.doOnce(context.Background(), func(ctx context.Context) error {
				_, hasTx = ctx.Value(txKey{}).(*sql.Tx)
				xid = currentXID(ctx, t, r.db)
				return nil
			})

			require.NoError(t, err)
			assert.True(t, hasTx)
			assert.Equal(t, 1, r.relay.Counts().Commit)
			assert.Equal(t, 0, r.relay.Counts().Rollback)
			requireXactStatus(t, "committed", xid)
			r.requireConnReturned(t)
		})

		t.Run("借りた接続が使えなければ database/sql が借り直し、Conn も fn も 1 回だけ呼んで確定する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.DBConnection.MaxConns, in.DBConnection.MinConns = 2, 0
			})
			dbCfg := config.NewDatabaseConfig(cfg)
			poolCfg, err := pgxpool.ParseConfig(DSNWithTimeZoneString(dbCfg, config.NewOperatingSystemConfig(cfg)))
			require.NoError(t, err)
			counter := &borrowCounter{}
			poolCfg.PrepareConn = counter.prepare
			db, err := openPool(poolCfg, dbCfg, config.NewDBConnectionConfig(cfg), counter)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			lender := &lentConns{DatabaseDriver: db}
			// 返し忘れた接続が残ると、db を閉じる所で止まる。
			t.Cleanup(func() {
				for _, conn := range lender.conns {
					_ = conn.Close()
				}
			})
			m := NewTransactionManager(lender, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			counter.refuse.Store(true)

			attempts := 0
			var xid string
			err = m.Do(ctx, func(ctx context.Context) error {
				attempts++
				return Gorm(ctx, db).Raw("SELECT pg_current_xact_id()::text").Row().Scan(&xid)
			})

			require.NoError(t, err)
			requireXactStatus(t, "committed", xid)
			assert.Equal(t, 1, attempts)
			assert.Equal(t, 1, lender.calls)
			assert.Zero(t, db.Stats().AcquiredConns())
			assert.Equal(t, int32(1), counter.refused.Load())
			assert.Equal(t, int32(2), counter.borrowed.Load())
		})

		t.Run("COMMIT の応答を待つ間に要求が取り消されても、確定した結果を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			held, release := r.hold(t, pgrelay.CommandCommit)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var xid string
			after(t, held, func() {
				cancel()
				release()
			})
			err := r.bounded(t, func() error {
				return r.m.doOnce(ctx, func(ctx context.Context) error {
					return Gorm(ctx, r.db).Raw("SELECT pg_current_xact_id()::text").Scan(&xid).Error
				})
			})

			require.NoError(t, err)
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			requireXactStatus(t, "committed", xid)
		})

		t.Run("COMMIT の応答を待つ間に要求の期限が切れても、確定した結果を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			r.m.commitTimeout = time.Minute
			held, release := r.hold(t, pgrelay.CommandCommit)
			ctx := expiringContext{done: make(chan struct{})}

			var xid string
			after(t, held, func() {
				close(ctx.done)
				// 期限に合わせて COMMIT を止める実装なら、応答より先に止まるだけの間を置く。
				time.AfterFunc(4*expiringSoon, release)
			})
			err := r.bounded(t, func() error {
				return r.m.doOnce(ctx, func(ctx context.Context) error {
					return Gorm(ctx, r.db).Raw("SELECT pg_current_xact_id()::text").Row().Scan(&xid)
				})
			})

			require.NoError(t, err)
			require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
			requireXactStatus(t, "committed", xid)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続の取得が失敗した場合は fn を実行せず生のエラーを返す", func(t *testing.T) {
			t.Parallel()

			connErr := &pgconn.PgError{Code: "40001"}
			m := &txManager{db: &stubDriver{connErr: connErr}, logger: logging.NewTestLogger(t)}

			called := false
			err := m.doOnce(context.Background(), func(context.Context) error {
				called = true
				return nil
			})

			require.ErrorIs(t, err, connErr)
			assert.False(t, called)
		})

		t.Run("BEGIN の応答を待つ間に取り消されたら、fn を実行せず取り消しを返し、接続を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			held, _ := r.hold(t, pgrelay.CommandBegin)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			after(t, held, cancel)

			var called atomic.Bool
			err := r.bounded(t, func() error {
				return r.m.Do(ctx, func(context.Context) error {
					called.Store(true)
					return nil
				})
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.False(t, called.Load())
			assert.Equal(t, 1, r.relay.Counts().Begin)
			r.requireConnReturned(t)
		})

		t.Run("BEGIN の応答を待つ間に期限が切れたら、fn を実行せず期限切れを返し、期限切れとして計測する", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			held, _ := r.hold(t, pgrelay.CommandBegin)
			ctx, cancel := context.WithTimeout(context.Background(), beginDeadline)
			defer cancel()

			var called atomic.Bool
			err := r.bounded(t, func() error {
				return r.m.Do(ctx, func(context.Context) error {
					called.Store(true)
					return nil
				})
			})

			requireHeld(t, held)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
			assert.False(t, called.Load())
			assert.Equal(t, errorClassTimeout, r.ended.errorClassOf("begin"))
			r.requireConnReturned(t)
		})

		t.Run("BEGIN が失敗した場合は fn を実行せず、結果不明にもせず、接続を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			r.relay.Expect(pgrelay.CommandBegin, &pgrelay.Directive{Action: pgrelay.ActionDrop})

			called := false
			err := r.m.doOnce(context.Background(), func(context.Context) error {
				called = true
				return nil
			})

			require.Error(t, err)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.False(t, called)
			r.requireConnReturned(t)
		})

		t.Run("BEGIN が SQLSTATE を返した場合は fn を実行せず、その SQLSTATE を残して返す", func(t *testing.T) {
			t.Parallel()

			conn, err := sharedTestDriver(t).Conn(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			_, err = conn.ExecContext(context.Background(), "BEGIN")
			require.NoError(t, err)
			_, err = conn.ExecContext(context.Background(), "SELECT 1 / 0")
			require.Error(t, err)
			m := &txManager{db: &stubDriver{conn: conn}, logger: logging.NewTestLogger(t)}

			called := false
			err = m.doOnce(context.Background(), func(context.Context) error {
				called = true
				return nil
			})

			requirePgCode(t, err, "25P02")
			assert.False(t, called)
		})

		t.Run("fn が失敗した場合はロールバックしコミットせずそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			fnErr := xerrors.New("fn failed")

			err := r.m.doOnce(context.Background(), func(context.Context) error { return fnErr })

			require.ErrorIs(t, err, fnErr)
			assert.Equal(t, 1, r.relay.Counts().Rollback)
			assert.Equal(t, 0, r.relay.Counts().Commit)
			r.requireConnReturned(t)
		})

		t.Run("fn の間に要求が取り消されたら、COMMIT を送らずロールバックする", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var xid string
			err := r.m.doOnce(ctx, func(ctx context.Context) error {
				xid = currentXID(ctx, t, r.db)
				cancel()
				return nil
			})

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 0, r.relay.Counts().Commit)
			assert.Equal(t, 1, r.relay.Counts().Rollback)
			requireXactStatus(t, "aborted", xid)
			r.requireConnReturned(t)
			assert.Empty(t, r.logged())
		})

		t.Run("fn の間に要求が取り消され、ロールバックも失敗したら、両方の理由をログに残す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			r.relay.Expect(pgrelay.CommandRollback, &pgrelay.Directive{Action: pgrelay.ActionDrop})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := r.m.doOnce(ctx, func(context.Context) error {
				cancel()
				return nil
			})

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 0, r.relay.Counts().Commit)
			assert.Equal(t, 1, r.relay.Counts().Rollback)
			failed := r.logged()
			require.Len(t, failed, 1)
			assert.Equal(t, "Failed to rollback transaction", failed[0]["msg"])
			assert.Equal(t, context.Canceled.Error(), failed[0][logging.OriginalErrorKey])
			assert.NotEmpty(t, failed[0][logging.ErrorKey])
			assert.NotEqual(t, context.Canceled.Error(), failed[0][logging.ErrorKey])
			r.requireConnReturned(t)
		})

		t.Run("COMMIT が競合で失敗した場合はロールバックせず、確定していないエラーとして SQLSTATE を残して返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			var xid string
			err := r.m.doOnce(context.Background(), func(ctx context.Context) error {
				xid = currentXID(ctx, t, r.db)
				return FailCommitWith(ctx, r.db, "40P01")
			})

			requirePgCode(t, err, "40P01")
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, 1, r.relay.Counts().Commit)
			assert.Equal(t, 0, r.relay.Counts().Rollback)
			requireXactStatus(t, "aborted", xid)
			r.requireConnReturned(t)
		})

		t.Run("COMMIT が競合以外で失敗した場合はロールバックせず、SQLSTATE を残して結果不明を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			err := r.m.doOnce(context.Background(), func(ctx context.Context) error {
				return FailCommitWith(ctx, r.db, "23505")
			})

			requirePgCode(t, err, "23505")
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, 0, r.relay.Counts().Rollback)
			r.requireConnReturned(t)
		})

		t.Run("COMMIT の応答が期限までに届かなければ、確定していても結果不明を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			held, _ := r.hold(t, pgrelay.CommandCommit)

			var (
				xid      string
				attempts int
			)
			err := r.bounded(t, func() error {
				return r.m.Do(context.Background(), func(ctx context.Context) error {
					attempts++
					return Gorm(ctx, r.db).Raw("SELECT pg_current_xact_id()::text").Scan(&xid).Error
				})
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, 1, attempts)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			requireHeld(t, held)
			assert.Equal(t, errorClassTimeout, r.ended.errorClassOf("commit"))
			requireXactStatus(t, "committed", xid)
			r.requireConnReturned(t)
		})

		t.Run("COMMIT の競合で再試行した後、COMMIT の応答が届かなければ、そこで止めて結果不明を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			var xids []string
			var held <-chan struct{}
			err := r.bounded(t, func() error {
				return r.m.Do(context.Background(), func(ctx context.Context) error {
					var xid string
					if err := Gorm(ctx, r.db).Raw("SELECT pg_current_xact_id()::text").Scan(&xid).Error; err != nil {
						return err
					}
					xids = append(xids, xid)
					if len(xids) == 1 {
						return FailCommitWith(ctx, r.db, "40001")
					}
					held, _ = r.hold(t, pgrelay.CommandCommit)
					return nil
				})
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			require.Len(t, xids, 2)
			requireHeld(t, held)
			assert.Equal(t, 2, r.relay.Counts().Commit)
			requireXactStatus(t, "aborted", xids[0])
			requireXactStatus(t, "committed", xids[1])
			r.requireConnReturned(t)
		})

		t.Run("COMMIT が届く前に接続が切れたら、確定していなくても結果不明を返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			r.relay.Expect(pgrelay.CommandCommit, &pgrelay.Directive{Action: pgrelay.ActionDrop})

			var xid string
			attempts := 0
			err := r.m.Do(context.Background(), func(ctx context.Context) error {
				attempts++
				xid = currentXID(ctx, t, r.db)
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, 1, attempts)
			requireXactStatus(t, "aborted", xid)
			r.requireConnReturned(t)
		})

		t.Run("ROLLBACK の応答が期限までに届かなければ、ログを残し接続を返して fn のエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			held, _ := r.hold(t, pgrelay.CommandRollback)
			fnErr := xerrors.New("fn failed")

			err := r.bounded(t, func() error {
				return r.m.doOnce(context.Background(), func(context.Context) error { return fnErr })
			})

			require.ErrorIs(t, err, fnErr)
			requireHeld(t, held)
			assert.Equal(t, errorClassTimeout, r.ended.errorClassOf("rollback"))
			failed := r.logged()
			require.Len(t, failed, 1)
			assert.Equal(t, "Failed to rollback transaction", failed[0]["msg"])
			assert.Contains(t, failed[0][logging.ErrorKey], context.DeadlineExceeded.Error())
			r.requireConnReturned(t)
		})

		t.Run("ログの文は決まった項目だけになり、返すエラーは変わらない", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			r.relay.Expect(pgrelay.CommandRollback, &pgrelay.Directive{Action: pgrelay.ActionDrop})
			fnErr := newDetailedPgError()

			err := r.m.doOnce(context.Background(), func(context.Context) error { return fnErr })

			assert.Same(t, fnErr, err)
			failed := r.logged()
			require.Len(t, failed, 1)
			requireFixedText(t, failed[0], logging.OriginalErrorKey)
			r.requireConnReturned(t)
		})

		t.Run("panic の値がエラーなら、ログの文は値の型だけになり、再送出する値は変わらない", func(t *testing.T) {
			t.Parallel()
			requirePanicTypeLogged(t, newDetailedPgError(), "panic: *pgconn.PgError")
		})

		t.Run("panic の値が文字列なら、ログの文は値の型だけになり、再送出する値は変わらない", func(t *testing.T) {
			t.Parallel()
			requirePanicTypeLogged(t, "valuemark", "panic: string")
		})

		t.Run("終わった tx の ctx からは SQL を送らない", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			captured := make(chan context.Context, 1)
			require.NoError(t, r.m.doOnce(context.Background(), func(ctx context.Context) error {
				captured <- ctx
				return nil
			}))
			ended := <-captured
			before := len(r.relay.Events())

			err := Gorm(ended, r.db).Exec("SELECT 1").Error

			require.ErrorIs(t, err, sql.ErrTxDone)
			assert.Len(t, r.relay.Events(), before)
		})

		t.Run("fn が panic した場合はロールバックして panic を再送出する", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			assert.PanicsWithValue(t, "boom", func() {
				_ = r.m.doOnce(context.Background(), func(context.Context) error { panic("boom") })
			})
			assert.Equal(t, 1, r.relay.Counts().Rollback)
			assert.Equal(t, 0, r.relay.Counts().Commit)
			r.requireConnReturned(t)
		})

		t.Run("fn が runtime.Goexit で中断した場合もロールバックする", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)

			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = r.m.doOnce(context.Background(), func(context.Context) error {
					runtime.Goexit()
					return nil
				})
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("Goexit 中断時にロールバックされなかった")
			}

			assert.Equal(t, 1, r.relay.Counts().Rollback)
			assert.Equal(t, 0, r.relay.Counts().Commit)
			r.requireConnReturned(t)
		})
	})
}

func Test_txTimeoutError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("context の期限切れと取り消しの、どちらとも一致しない", func(t *testing.T) {
			t.Parallel()
			require.NotEmpty(t, errTxTimeout.Error())
			require.NotErrorIs(t, errTxTimeout, context.DeadlineExceeded)
			require.NotErrorIs(t, errTxTimeout, context.Canceled)
		})
	})
}

func Test_txCancelCause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要求の期限切れは、期限切れの印にする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, txCancelCause(context.DeadlineExceeded), errTxTimeout)
		})

		t.Run("要求の取り消しは、期限切れの印にしない", func(t *testing.T) {
			t.Parallel()
			require.Equal(t, context.Canceled, txCancelCause(context.Canceled))
		})
	})
}

func Test_beginTx(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いた後に ctx が終わっても、tx は取り消されない", func(t *testing.T) {
			t.Parallel()

			conn, err := sharedTestDriver(t).Conn(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			ctx, cancel := context.WithCancel(context.Background())
			txCtx, cancelTx := context.WithCancelCause(context.Background())
			defer cancelTx(nil)

			tx, err := beginTx(ctx, txCtx, cancelTx, conn)
			require.NoError(t, err)
			cancel()

			require.NoError(t, txCtx.Err())
			_, err = tx.ExecContext(context.Background(), "SELECT 1")
			require.NoError(t, err)
			require.NoError(t, tx.Rollback())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("BEGIN の成功と同時に ctx が終わったら、AfterFunc が動く前でも tx を取り消して ctx のエラーを返す", func(t *testing.T) {
			t.Parallel()

			db := sharedTestDriver(t)
			conn, err := db.Conn(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			txCtx, cancelTx := context.WithCancelCause(context.Background())
			defer cancelTx(nil)

			tx, err := beginTx(endedContext{}, txCtx, cancelTx, conn)

			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Nil(t, tx)
			require.ErrorIs(t, context.Cause(txCtx), errTxTimeout)
		})
	})
}

func newDetailedPgError() *pgconn.PgError {
	return &pgconn.PgError{Severity: "ERROR", Code: "23505", Message: "valuemark", Detail: "valuemark"}
}

func requireFixedText(t *testing.T, fields map[string]any, key string) {
	t.Helper()

	require.Zero(t, strings.Count(fmt.Sprintf("%+v", fields), "valuemark"), "説明の文がログに出た")
	require.Equal(t, "ERROR (SQLSTATE 23505)", fields[key])
}

func requirePanicTypeLogged(t *testing.T, value any, text string) {
	t.Helper()

	r := newRelayedTx(t)
	r.relay.Expect(pgrelay.CommandRollback, &pgrelay.Directive{Action: pgrelay.ActionDrop})

	assert.PanicsWithValue(t, value, func() {
		_ = r.m.doOnce(context.Background(), func(context.Context) error { panic(value) })
	})

	failed := r.logged()
	require.Len(t, failed, 1)
	assert.NotContains(t, fmt.Sprintf("%+v", failed[0]), "valuemark")
	assert.Equal(t, text, failed[0][logging.PanicKey])
	r.requireConnReturned(t)
}

func Test_txManager_commit(t *testing.T) {
	t.Parallel()

	commit := func(err error) error {
		m := &txManager{commitTimeout: time.Minute}
		return m.commit(context.Background(), func(error) {}, &stubTx{commitErr: err})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定したら nil を返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, commit(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロールバックの確定は結果不明にしない", func(t *testing.T) {
			t.Parallel()
			err := commit(pgx.ErrTxCommitRollback)
			require.ErrorIs(t, err, pgx.ErrTxCommitRollback)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("送る前に失敗したと分かるエラーは結果不明にしない", func(t *testing.T) {
			t.Parallel()
			err := commit(closedConnError{})
			require.ErrorIs(t, err, pgconn.ErrConnClosed)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("送っていないと分かるエラーは、そのまま返す", func(t *testing.T) {
			t.Parallel()
			unsent := unsentError{cause: xerrors.New("connection closed")}
			require.Equal(t, unsent, commit(unsent))
		})

		t.Run("送っていないと分かる取り消しは、結果不明にも期限切れにもしない", func(t *testing.T) {
			t.Parallel()
			err := commit(unsentError{cause: context.Canceled})
			require.ErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("送った後の期限切れは、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			err := commit(context.DeadlineExceeded)
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("制約違反の ERROR は、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			err := commit(&pgconn.PgError{Severity: "ERROR", Code: "23505"})
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			requirePgCode(t, err, "23505")
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("サーバーが接続を終わらせる FATAL は、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			err := commit(&pgconn.PgError{Severity: "FATAL", Code: "57P01"})
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			requirePgCode(t, err, "57P01")
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("接続が使えないというエラーは、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			lost := sqldriver.ErrBadConn
			err := commit(lost)
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.ErrorIs(t, err, lost)
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("応答を読めない通信のエラーは、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			lost := &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}
			err := commit(lost)
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.ErrorIs(t, err, lost)
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("応答の途中でサーバが閉じた接続は、結果不明にして再試行しない", func(t *testing.T) {
			t.Parallel()
			err := commit(io.ErrUnexpectedEOF)
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.False(t, isRetryableAttempt(err))
		})

		t.Run("送る前に自分の期限で止めたら、取り消しではなく期限切れにする", func(t *testing.T) {
			t.Parallel()
			txCtx, cancelTx := context.WithCancelCause(context.Background())
			cancelTx(errTxTimeout)
			unsent := xerrors.Join(closedConnError{}, context.Canceled)
			m := &txManager{commitTimeout: time.Minute}

			err := m.commit(txCtx, cancelTx, &stubTx{commitErr: unsent})

			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("commitTimeout を過ぎたら、期限切れの印で tx を取り消す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				txCtx, cancelTx := context.WithCancelCause(context.Background())
				defer cancelTx(nil)
				m := &txManager{commitTimeout: time.Minute}
				done := make(chan error, 1)
				go func() {
					done <- m.commit(txCtx, cancelTx, &stubTx{commitErr: context.Canceled, wait: txCtx.Done()})
				}()

				time.Sleep(time.Minute - time.Nanosecond)
				synctest.Wait()
				require.NoError(t, txCtx.Err())
				time.Sleep(time.Nanosecond)
				synctest.Wait()

				require.ErrorIs(t, context.Cause(txCtx), errTxTimeout)
				require.ErrorIs(t, <-done, apperror.ErrOutcomeUnknown)
			})
		})

		t.Run("DB が返した serialization_failure は、結果不明にしない", func(t *testing.T) {
			t.Parallel()
			conflict := &pgconn.PgError{Code: "40001"}
			err := commit(conflict)
			assert.Same(t, conflict, err)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("DB が返した deadlock_detected は、結果不明にしない", func(t *testing.T) {
			t.Parallel()
			conflict := &pgconn.PgError{Code: "40P01"}
			err := commit(conflict)
			assert.Same(t, conflict, err)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})

		t.Run("FATAL の serialization_failure も、結果不明にせず、再試行の対象として返す", func(t *testing.T) {
			t.Parallel()
			conflict := &pgconn.PgError{Severity: "FATAL", Code: "40001"}
			err := commit(conflict)
			assert.Same(t, conflict, err)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.True(t, isRetryableAttempt(err))
		})

		t.Run("FATAL の deadlock_detected も、結果不明にせず、再試行の対象として返す", func(t *testing.T) {
			t.Parallel()
			conflict := &pgconn.PgError{Severity: "FATAL", Code: "40P01"}
			err := commit(conflict)
			assert.Same(t, conflict, err)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.True(t, isRetryableAttempt(err))
		})

		t.Run("DB が返したほかのエラーは、原因を残して結果不明にする", func(t *testing.T) {
			t.Parallel()
			err := commit(&pgconn.PgError{Severity: "FATAL", Code: "40003", Message: "valuemark"})
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
			requirePgCode(t, err, "40003")
			require.Zero(t, strings.Count(err.Error(), "valuemark"), "説明の文がエラーに出た")
			assert.Contains(t, err.Error(), "FATAL (SQLSTATE 40003)")
		})
	})
}

func Test_txManager_rollback(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロールバックが成功した場合はログを出さない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			tx := &stubTx{}
			m := &txManager{logger: logger, cleanupTimeout: time.Minute}

			m.rollback(context.Background(), func(error) {}, tx)

			assert.Equal(t, 1, tx.rollbacks)
			assert.Zero(t, observed.Len())
		})

		t.Run("要求の ctx がキャンセル済みでも、DB でロールバックが済む", func(t *testing.T) {
			t.Parallel()

			r := newRelayedTx(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fnErr := xerrors.New("fn failed")

			var xid string
			err := r.m.doOnce(ctx, func(ctx context.Context) error {
				xid = currentXID(ctx, t, r.db)
				cancel()
				return fnErr
			})

			require.ErrorIs(t, err, fnErr)
			assert.Equal(t, 1, r.relay.Counts().Rollback)
			requireXactStatus(t, "aborted", xid)
			assert.Empty(t, r.logged())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cleanupTimeout を過ぎたら tx を取り消し、先に終わった tx のエラーも期限切れとして残す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				logger, logs := logging.NewObservedTestLogger(t)
				txCtx, cancelTx := context.WithCancelCause(context.Background())
				defer cancelTx(nil)
				m := &txManager{logger: logger, cleanupTimeout: time.Minute}
				done := make(chan struct{})
				go func() {
					defer close(done)
					m.rollback(txCtx, cancelTx, &stubTx{rollbackErr: sql.ErrTxDone, wait: txCtx.Done()})
				}()

				time.Sleep(time.Minute - time.Nanosecond)
				synctest.Wait()
				require.NoError(t, txCtx.Err())
				time.Sleep(time.Nanosecond)
				synctest.Wait()

				require.ErrorIs(t, context.Cause(txCtx), errTxTimeout)
				<-done
				failed := logs.FilterMessage("Failed to rollback transaction").All()
				require.Len(t, failed, 1)
				assert.Contains(t, failed[0].ContextMap()[logging.ErrorKey], context.DeadlineExceeded.Error())
			})
		})

		t.Run("ログの文は決まった項目だけになる", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			m := &txManager{logger: logger, cleanupTimeout: time.Minute}

			m.rollback(context.Background(), func(error) {}, &stubTx{rollbackErr: newDetailedPgError()})

			entries := observed.FilterMessage("Failed to rollback transaction").All()
			require.Len(t, entries, 1)
			requireFixedText(t, entries[0].ContextMap(), logging.ErrorKey)
		})

		t.Run("ロールバックが失敗した場合は追加フィールドを併記してエラーログを残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLoggerWithCaller(t)
			tx := &stubTx{rollbackErr: xerrors.New("rollback failed")}
			m := &txManager{logger: logger, cleanupTimeout: time.Minute}

			m.rollback(context.Background(), func(error) {}, tx, logging.String("phase", "commit"))

			entries := observed.FilterMessage("Failed to rollback transaction").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "error", entries[0].Level.String())
			assert.Regexp(t, `/driver\.\(\*txManager\)\.rollback$`, entries[0].Caller.Function)
			ctxMap := entries[0].ContextMap()
			assert.Contains(t, ctxMap, string(logging.ErrorKey))
			assert.Equal(t, "commit", ctxMap["phase"])
		})
	})
}

func Test_withTx(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したトランザクションをcontextから取り出せる形で保持する", func(t *testing.T) {
			t.Parallel()

			tx := &sql.Tx{}

			got, ok := withTx(context.Background(), tx).Value(txKey{}).(*sql.Tx)

			require.True(t, ok)
			assert.Same(t, tx, got)
		})

		t.Run("元のcontextは書き換えずトランザクションを持たないまま残る", func(t *testing.T) {
			t.Parallel()

			base := context.Background()
			withTx(base, &sql.Tx{})

			assert.Nil(t, base.Value(txKey{}))
		})

		t.Run("入れ子で設定した場合は内側のトランザクションが有効になる", func(t *testing.T) {
			t.Parallel()

			outer, inner := &sql.Tx{}, &sql.Tx{}

			got, ok := withTx(withTx(context.Background(), outer), inner).Value(txKey{}).(*sql.Tx)

			require.True(t, ok)
			assert.Same(t, inner, got)
		})
	})
}
