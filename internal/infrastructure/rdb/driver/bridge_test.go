package driver

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bridgeWait  = 20 * time.Second
	bridgeStuck = 6 * bridgeWait
	queuedSQL   = "SELECT 'queued'"

	pgErrDivisionByZero = "22012"
	pgErrInFailedTx     = "25P02"
	pgErrUndefinedTable = "42P01"
	pgErrAdminShutdown  = "57P01"
)

type bridgeFixture struct {
	db     DatabaseDriver
	conn   *sql.Conn
	tx     *sql.Tx
	bridge *Bridge
	txErr  func() error
	sent   *bridgeTracer
}

// bridgeTracer は、recordingQueryTracer に加えて、pgx に届いた queuedSQL も数えます。
type bridgeTracer struct {
	recordingQueryTracer

	queued atomic.Int64
}

type queuedResult struct {
	firstErr, queuedErr error
	recovered           any
}

type injectedArg struct{ inject func() error }

func (b *bridgeTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if data.SQL == queuedSQL {
		b.queued.Add(1)
	}
	return b.recordingQueryTracer.TraceQueryStart(ctx, conn, data)
}

func (a injectedArg) Value() (sqldriver.Value, error) { return "", a.inject() }

func openBridge(t *testing.T, db DatabaseDriver) *bridgeFixture {
	t.Helper()

	sqlDB, err := OpenSharedSQLDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	conn, err := sqlDB.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	txCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tx, err := conn.BeginTx(txCtx, nil)
	require.NoError(t, err)

	return &bridgeFixture{db: db, conn: conn, tx: tx, bridge: NewBridge(conn, cancel), txErr: txCtx.Err}
}

// openTracedBridge は、送った SQL を sent で数えられる、上限 1 本の専用の pool で橋渡しを開きます。
func openTracedBridge(t *testing.T) *bridgeFixture {
	t.Helper()

	stopIfStuck(t)
	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.Host = "localhost"
		in.DBConnection.MaxConns = 1
	})
	sent := &bridgeTracer{}
	db, err := NewTracedDB(
		config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), sent,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := openBridge(t, db)
	f.sent = sent
	return f
}

// onBoth は、pgx の tx と橋渡しのそれぞれで run を呼び、結果をこの順で返します。接続は同時に 1 本しか借りません。
func onBoth[T any](t *testing.T, run func(q DBTX) T) (T, T) {
	t.Helper()

	db := sharedTestDriver(t)
	direct := func() T {
		tx, err := db.Begin(context.Background())
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(context.Background()) }()
		return run(tx)
	}()

	return direct, run(openBridge(t, db).bridge)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func requirePgCode(t *testing.T, err error, code string) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, code, pgErr.Code)
}

// requireRefusedUnsent は、橋渡しの 3 つの入口が want を返し、SQL を 1 つも送らないことを確かめます。
func requireRefusedUnsent(ctx context.Context, t *testing.T, f *bridgeFixture, want error) {
	t.Helper()

	before := f.sent.started.Load()
	_, err := f.bridge.Exec(ctx, "SELECT 1")
	require.ErrorIs(t, err, want)
	rows, err := f.bridge.Query(ctx, "SELECT 1")
	require.ErrorIs(t, err, want)
	require.ErrorIs(t, rows.Err(), want)
	assert.False(t, rows.Next())
	var n int
	require.ErrorIs(t, f.bridge.QueryRow(ctx, "SELECT 1").Scan(&n), want)
	assert.Equal(t, before, f.sent.started.Load())
}

// stopIfStuck は、後始末まで含めて試験が止まったら、試験のプロセスを終わらせます。
// 接続のロックを待つ処理は ctx でも後始末でも止められず、試験の goroutine の panic は後始末を先に実行するためです。
func stopIfStuck(t *testing.T) {
	t.Helper()

	name := t.Name()
	timer := time.AfterFunc(bridgeStuck, func() { panic("止まったまま終わらない: " + name) })
	t.Cleanup(func() { timer.Stop() })
}

// finishes は、run が期限の中で終わったかを返します。終わらなければ、tx を取り消して終わらせます。
func (f *bridgeFixture) finishes(run func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
		return true
	case <-time.After(bridgeWait):
	}
	f.bridge.cancelTx()
	<-done
	return false
}

// waitsForTurn は、b の別の呼び出しが終わるのを待つ goroutine が現れれば true、その前に done が閉じるか期限が過ぎれば
// false を返します。
func waitsForTurn(b *Bridge, done <-chan struct{}) bool {
	lock := fmt.Sprintf("%p", &b.mu)
	buf := make([]byte, 1<<20)
	for limit := time.Now().Add(bridgeWait / 2); time.Now().Before(limit); {
		select {
		case <-done:
			return false
		case <-time.After(5 * time.Millisecond):
		}
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, 2*len(buf))
			continue
		}
		for g := range strings.SplitSeq(string(buf[:n]), "\n\n") {
			if strings.Contains(g, "[sync.Mutex.Lock") && strings.Contains(g, lock) {
				return true
			}
		}
	}
	return false
}

// execQueued は、queuedSQL を実行する関数と、その ctx を取り消す関数を返します。
func execQueued(b *Bridge) (func() error, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	return func() error {
		_, err := b.Exec(ctx, queuedSQL)
		return err
	}, cancel
}

// queuedCall は、1 つ目の呼び出しを引数の変換で止め、queued が順番を待ち始めてから whileQueued を呼び、
// 1 つ目を leave で抜けさせます。queued の SQL が pgx に届いていないことも確かめます。
func queuedCall(t *testing.T, f *bridgeFixture, queued func() error, whileQueued func(), leave func() error) queuedResult {
	t.Helper()

	var got queuedResult
	waited := false
	require.True(t, f.finishes(func() {
		entered, release := make(chan struct{}), make(chan struct{})
		first, second := make(chan struct{}), make(chan struct{})
		var once sync.Once
		go func() {
			defer close(first)
			defer func() { got.recovered = recover() }()
			_, got.firstErr = f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error {
				once.Do(func() { close(entered) })
				<-release
				return leave()
			}})
		}()
		select {
		case <-entered:
		case <-first:
			return
		}
		go func() {
			defer close(second)
			got.queuedErr = queued()
		}()
		waited = waitsForTurn(f.bridge, second)
		whileQueued()
		close(release)
		<-first
		<-second
	}))
	require.True(t, waited, "順番を待たなかった: %+v", got)
	assert.Zero(t, f.sent.queued.Load())
	return got
}

func requireReleased(t *testing.T, f *bridgeFixture) {
	t.Helper()

	require.ErrorIs(t, f.txErr(), context.Canceled)
	require.True(t, f.finishes(func() { _ = f.conn.Close() }))
	require.ErrorIs(t, f.conn.PingContext(context.Background()), sql.ErrConnDone)
	require.Eventually(t, func() bool { return f.db.Stats().AcquiredConns() == 0 }, bridgeWait, 10*time.Millisecond)
}

func Test_closedConnError_Error(t *testing.T) {
	t.Parallel()

	assert.Equal(t, pgconn.ErrConnClosed.Error(), closedConnError{}.Error())
}

func Test_closedConnError_Unwrap(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, closedConnError{}, pgconn.ErrConnClosed)
}

func Test_closedConnError_SafeToRetry(t *testing.T) {
	t.Parallel()

	assert.True(t, pgconn.SafeToRetry(closedConnError{}))
}

func TestNewBridge(t *testing.T) {
	t.Parallel()

	f := openBridge(t, sharedTestDriver(t))

	var bridged, own int
	require.NoError(t, f.bridge.QueryRow(context.Background(), "SELECT pg_backend_pid()").Scan(&bridged))
	require.NoError(t, f.tx.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&own))
	assert.Equal(t, own, bridged)
}

func TestWithBridge(t *testing.T) {
	t.Parallel()

	b := NewBridge(nil, nil)
	base := context.Background()
	assert.Same(t, b, New(WithBridge(base, b), nil))
	assert.Nil(t, base.Value(bridgeKey{}))
}

func TestBridge_End(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中の呼び出しが終わるまで待つ", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var execErr error
			waited := false
			require.True(t, f.finishes(func() {
				executed, ended := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(executed)
					_, execErr = f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error {
						close(entered)
						<-release
						return nil
					}})
				}()
				select {
				case <-entered:
				case <-executed:
					return
				}
				go func() {
					defer close(ended)
					f.bridge.End()
				}()
				waited = waitsForTurn(f.bridge, ended)
				close(release)
				<-executed
				<-ended
			}))
			require.NoError(t, execErr)
			assert.True(t, waited)
			requireRefusedUnsent(context.Background(), t, f, ErrBridgeEnded)
			require.NoError(t, f.tx.Commit())
		})

		t.Run("先に並んでいた呼び出しも、終わりを告げた後は SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			queued, cancel := execQueued(f.bridge)
			defer cancel()
			ended := make(chan struct{})
			got := queuedCall(t, f, queued, func() {
				go func() {
					defer close(ended)
					f.bridge.End()
				}()
				for limit := time.Now().Add(bridgeWait / 2); !f.bridge.ended.Load() && time.Now().Before(limit); {
					time.Sleep(time.Millisecond)
				}
			}, func() error { return nil })
			require.True(t, f.finishes(func() { <-ended }))
			require.NoError(t, got.firstErr)
			require.ErrorIs(t, got.queuedErr, ErrBridgeEnded)
			require.NoError(t, f.tx.Commit())
		})

		t.Run("tx がまだ開いていても、終わりを告げた後は SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			f.bridge.End()
			requireRefusedUnsent(context.Background(), t, f, ErrBridgeEnded)
			require.NoError(t, f.tx.Commit())
		})
	})
}

func TestBridge_Exec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新件数は 0 件・1 件・複数件とも pgx の tx と同じ", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) []string {
				ctx := context.Background()
				_, err := q.Exec(ctx, "CREATE TEMP TABLE bridge_exec (n int) ON COMMIT DROP")
				require.NoError(t, err)
				many, err := q.Exec(ctx, "INSERT INTO bridge_exec SELECT generate_series(1, 3)")
				require.NoError(t, err)
				one, err := q.Exec(ctx, "UPDATE bridge_exec SET n = 9 WHERE n = $1", 1)
				require.NoError(t, err)
				none, err := q.Exec(ctx, "DELETE FROM bridge_exec WHERE n = $1", 100)
				require.NoError(t, err)
				return []string{many.String(), one.String(), none.String()}
			})
			assert.Equal(t, []string{"INSERT 0 3", "UPDATE 1", "DELETE 0"}, direct)
			assert.Equal(t, direct, bridged)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した tx では、次の文に PostgreSQL の 25P02 が返る", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			_, err := f.bridge.Exec(context.Background(), "SELECT 1 / 0")
			requirePgCode(t, err, pgErrDivisionByZero)
			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			requirePgCode(t, err, pgErrInFailedTx)
			require.ErrorIs(t, f.tx.Commit(), pgx.ErrTxCommitRollback)
		})
	})
}

func TestBridge_Query(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行を読み終える前に、同じ接続で次の文を実行できる", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			rows, err := f.bridge.Query(context.Background(), "SELECT generate_series(1, 2)")
			require.NoError(t, err)
			require.True(t, rows.Next())

			var other int
			require.NoError(t, f.tx.QueryRowContext(context.Background(), "SELECT 7").Scan(&other))
			assert.Equal(t, 7, other)

			var second int
			require.True(t, rows.Next())
			require.NoError(t, rows.Scan(&second))
			assert.Equal(t, 2, second)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備に失敗したエラーは、pgx の tx と同じくすぐ返り、Rows にも残る", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) []string {
				rows, err := q.Query(context.Background(), "SELECT n FROM bridge_missing")
				requirePgCode(t, err, pgErrUndefinedTable)
				assert.False(t, rows.Next())
				return []string{errText(err), errText(rows.Err())}
			})
			assert.Equal(t, direct, bridged)
		})
	})
}

func TestBridge_QueryRow(t *testing.T) {
	t.Parallel()

	direct, bridged := onBoth(t, func(q DBTX) int {
		var n int
		require.NoError(t, q.QueryRow(context.Background(), "SELECT $1::int + 1", 41).Scan(&n))
		return n
	})
	assert.Equal(t, 42, direct)
	assert.Equal(t, direct, bridged)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の変換に失敗した後も、同じ tx で同じ文がもう一度動く", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) string {
				const query = "SELECT $1::text || '-row'"
				var (
					wrong int
					got   string
				)
				require.Error(t, q.QueryRow(context.Background(), query, "same").Scan(&wrong))
				require.NoError(t, q.QueryRow(context.Background(), query, "same").Scan(&got))
				return got
			})
			assert.Equal(t, "same-row", direct)
			assert.Equal(t, direct, bridged)
		})
	})
}

func TestBridge_use(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の変換で panic しても、止まらずに伝わり、貸し出しを残さない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			var got any
			require.True(t, f.finishes(func() {
				defer func() { got = recover() }()
				_, _ = f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error { panic("injected") }})
			}))
			assert.Equal(t, "injected", got)
			requireReleased(t, f)
		})

		t.Run("引数の変換で goroutine が終わっても、止まらずに貸し出しを残さない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			reached, returned := false, false
			require.True(t, f.finishes(func() {
				_, _ = f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error {
					reached = true
					runtime.Goexit()
					return nil
				}})
				returned = true
			}))
			assert.True(t, reached)
			assert.False(t, returned)
			requireReleased(t, f)
		})

		t.Run("包まれた ErrBadConn でも、止まらずに返り、貸し出しを残さない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			var err error
			require.True(t, f.finishes(func() {
				_, err = f.bridge.Exec(context.Background(), "SELECT $1::text",
					injectedArg{func() error { return sqldriver.ErrBadConn }})
			}))
			require.ErrorIs(t, err, sqldriver.ErrBadConn)
			requireReleased(t, f)
		})

		t.Run("panic で抜けた呼び出しを待っていた呼び出しは、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			queued, cancel := execQueued(f.bridge)
			defer cancel()
			got := queuedCall(t, f, queued, func() {}, func() error { panic("injected") })
			assert.Equal(t, "injected", got.recovered)
			require.ErrorIs(t, got.queuedErr, ErrBridgeEnded)
			requireReleased(t, f)
		})

		t.Run("goroutine ごと終わった呼び出しを待っていた呼び出しは、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			queued, cancel := execQueued(f.bridge)
			defer cancel()
			got := queuedCall(t, f, queued, func() {}, func() error {
				runtime.Goexit()
				return nil
			})
			assert.Nil(t, got.recovered)
			require.ErrorIs(t, got.queuedErr, ErrBridgeEnded)
			requireReleased(t, f)
		})

		t.Run("ErrBadConn で抜けた呼び出しを待っていた呼び出しは、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			queued, cancel := execQueued(f.bridge)
			defer cancel()
			got := queuedCall(t, f, queued, func() {}, func() error { return sqldriver.ErrBadConn })
			assert.Nil(t, got.recovered)
			require.ErrorIs(t, got.firstErr, sqldriver.ErrBadConn)
			require.ErrorIs(t, got.queuedErr, ErrBridgeEnded)
			requireReleased(t, f)
		})

		t.Run("順番を待つ間に ctx が終わったら、SQL を送らずにそのエラー", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			queued, cancel := execQueued(f.bridge)
			got := queuedCall(t, f, queued, cancel, func() error { return nil })
			require.NoError(t, got.firstErr)
			require.ErrorIs(t, got.queuedErr, context.Canceled)
			require.NoError(t, f.tx.Commit())
		})

		t.Run("ctx が終わっていれば、別の呼び出しの終わりを待たずにそのエラー", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			nested, cancel := execQueued(f.bridge)
			cancel()
			var nestedErr error
			require.True(t, f.finishes(func() {
				_, _ = f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error {
					nestedErr = nested()
					return nil
				}})
			}))
			require.ErrorIs(t, nestedErr, context.Canceled)
			assert.Zero(t, f.sent.queued.Load())
			require.NoError(t, f.tx.Commit())
		})

		t.Run("ふつうのエラーでは tx を取り消さず、続けて使える", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			errArg := xerrors.New("bad argument")
			_, err := f.bridge.Exec(context.Background(), "SELECT $1::text", injectedArg{func() error { return errArg }})
			require.ErrorIs(t, err, errArg)
			require.NoError(t, f.txErr())
			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			require.NoError(t, err)
		})

		t.Run("行を読む途中で接続が切れても止まらず、その接続は pool に戻らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			rows, err := f.bridge.Query(context.Background(),
				"SELECT g, CASE WHEN g = 2 THEN pg_terminate_backend(pg_backend_pid()) END FROM generate_series(1, 3) AS g")
			require.NoError(t, err)
			rows.Close()
			requirePgCode(t, rows.Err(), pgErrAdminShutdown)

			require.True(t, f.finishes(func() {
				_ = f.tx.Rollback()
				_ = f.conn.Close()
			}))
			require.Eventually(t, func() bool { return f.db.Stats().AcquiredConns() == 0 }, bridgeWait, 10*time.Millisecond)
			require.NoError(t, f.db.Ping(context.Background()))
		})
	})
}

func TestBridgeEmptyOpenRows(t *testing.T) {
	t.Parallel()

	const (
		emptySQL = "SELECT 1 AS original WHERE false"
		laterSQL = "SELECT 2 AS later"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 行の結果を閉じずに次の文を実行すると、橋渡しを使わなくても、元の結果の列名が次の文のものになる", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			open, err := f.tx.QueryContext(context.Background(), emptySQL)
			require.NoError(t, err)
			defer func() { _ = open.Close() }()

			var n int
			require.NoError(t, f.tx.QueryRowContext(context.Background(), laterSQL).Scan(&n))

			columns, err := open.Columns()
			require.NoError(t, err)
			assert.Equal(t, []string{"later"}, columns)
			assert.False(t, open.Next())
			require.NoError(t, open.Err())
		})

		t.Run("次の文を橋渡しで実行しても、同じになる", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			open, err := f.tx.QueryContext(context.Background(), emptySQL)
			require.NoError(t, err)
			defer func() { _ = open.Close() }()

			var n int
			require.NoError(t, f.bridge.QueryRow(context.Background(), laterSQL).Scan(&n))

			columns, err := open.Columns()
			require.NoError(t, err)
			assert.Equal(t, []string{"later"}, columns)
			assert.False(t, open.Next())
			require.NoError(t, open.Err())
		})
	})
}

func Test_usablePgxConn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の中なら、その tx の pgx の接続を返す", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			require.NoError(t, f.conn.Raw(func(dc any) error {
				got, err := usablePgxConn(context.Background(), dc)
				require.NoError(t, err)
				want, ok := dc.(*stdlib.Conn)
				require.True(t, ok)
				assert.Same(t, want.Conn(), got)
				return nil
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pgx の接続でなければエラー", func(t *testing.T) {
			t.Parallel()

			_, err := usablePgxConn(context.Background(), struct{}{})
			require.ErrorIs(t, err, errBridgeNotPgx)
		})

		t.Run("ctx が終わっていれば SQL を送らずにそのエラーを返し、tx は続けられる", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			requireRefusedUnsent(ctx, t, f, context.Canceled)
			_, err := f.bridge.Exec(context.Background(), "SELECT 1")
			require.NoError(t, err)
			require.NoError(t, f.tx.Commit())
		})

		t.Run("接続が切れていれば、SQL を送らずにエラー", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			_, err := f.bridge.Exec(context.Background(), "SELECT pg_terminate_backend(pg_backend_pid())")
			requirePgCode(t, err, pgErrAdminShutdown)
			requireRefusedUnsent(context.Background(), t, f, pgconn.ErrConnClosed)
			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			assert.True(t, pgconn.SafeToRetry(err))
		})

		t.Run("終わりを告げ忘れても、確定した後の接続では SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Commit())
			require.NoError(t, f.conn.PingContext(context.Background()))
			requireRefusedUnsent(context.Background(), t, f, ErrBridgeEnded)
		})

		t.Run("終わりを告げ忘れても、取り消した後の接続では SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Rollback())
			require.NoError(t, f.conn.PingContext(context.Background()))
			requireRefusedUnsent(context.Background(), t, f, ErrBridgeEnded)
		})

		t.Run("接続を返した後は、pool の別の接続を使わずにエラー", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Rollback())
			require.NoError(t, f.conn.Close())
			requireRefusedUnsent(context.Background(), t, f, sql.ErrConnDone)
		})

		t.Run("開いたままの行があれば断り、その行は最後まで読め、閉じれば続けられる", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			const q = "SELECT g FROM generate_series(1, 3) AS g"
			warm, err := f.bridge.Query(context.Background(), q)
			require.NoError(t, err)
			warm.Close()

			open, err := f.tx.QueryContext(context.Background(), q)
			require.NoError(t, err)
			defer func() { _ = open.Close() }()
			require.True(t, open.Next())

			requireRefusedUnsent(context.Background(), t, f, ErrBridgeRowsOpen)

			got := []int{}
			for more := true; more; more = open.Next() {
				var n int
				require.NoError(t, open.Scan(&n))
				got = append(got, n)
			}
			require.NoError(t, open.Err())
			require.NoError(t, open.Close())
			assert.Equal(t, []int{1, 2, 3}, got)

			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			require.NoError(t, err)
			require.NoError(t, f.tx.Commit())
		})
	})
}
