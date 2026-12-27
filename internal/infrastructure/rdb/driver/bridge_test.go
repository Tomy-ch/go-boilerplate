package driver

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"runtime"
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
	bridgeWait = 20 * time.Second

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
	sent   *recordingQueryTracer
}

// injectedArg は、引数の変換の途中で inject を呼びます。
type injectedArg struct{ inject func() error }

func (a injectedArg) Value() (sqldriver.Value, error) { return "", a.inject() }

// openBridge は、db の接続 1 本で開いた tx の橋渡しを返します。tx と接続はテストの終わりに片付けます。
func openBridge(t *testing.T, db DatabaseDriver) *bridgeFixture {
	t.Helper()

	sqlDB, err := OpenSharedSQLDB(db)
	require.NoError(t, err)
	conn, err := sqlDB.Conn(context.Background())
	require.NoError(t, err)
	txCtx, cancel := context.WithCancel(context.Background())
	tx, err := conn.BeginTx(txCtx, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = tx.Rollback()
		cancel()
		_ = conn.Close()
		_ = sqlDB.Close()
	})

	return &bridgeFixture{db: db, conn: conn, tx: tx, bridge: NewBridge(conn, cancel), txErr: txCtx.Err}
}

// openTracedBridge は、送った SQL を sent で数えられる専用の pool で橋渡しを開きます。
func openTracedBridge(t *testing.T) *bridgeFixture {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	sent := &recordingQueryTracer{}
	db, err := NewTracedDB(
		config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), sent,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	f := openBridge(t, db)
	f.sent = sent
	return f
}

// onBoth は、pgx の tx と橋渡しのそれぞれで run を呼び、結果を返します。接続は同時に 1 本しか借りません。
func onBoth[T any](t *testing.T, run func(q DBTX) T) (direct, bridged T) {
	t.Helper()

	db := sharedTestDriver(t)
	tx, err := db.Begin(context.Background())
	require.NoError(t, err)
	direct = run(tx)
	require.NoError(t, tx.Rollback(context.Background()))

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
func requireRefusedUnsent(t *testing.T, f *bridgeFixture, want error) {
	t.Helper()

	before := f.sent.started.Load()
	ctx := context.Background()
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

// finishes は、run を別の goroutine で動かし、期限の中で終わったかを返します。
func finishes(run func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
		return true
	case <-time.After(bridgeWait):
		return false
	}
}

// requireReleased は、tx が取り消され、借りた接続の貸し出しが残らないことを確かめます。
func requireReleased(t *testing.T, f *bridgeFixture) {
	t.Helper()

	require.ErrorIs(t, f.txErr(), context.Canceled)
	require.True(t, finishes(func() { _ = f.conn.Close() }))
	require.ErrorIs(t, f.conn.PingContext(context.Background()), sql.ErrConnDone)
	require.Eventually(t, func() bool { return f.db.Stats().AcquiredConns() == 0 }, bridgeWait, 10*time.Millisecond)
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

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx がまだ開いていても、終わりを告げた後は SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			f.bridge.End()
			requireRefusedUnsent(t, f, ErrBridgeEnded)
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
				rows, err := q.Query(context.Background(), "SELECT * FROM bridge_missing")
				requirePgCode(t, err, pgErrUndefinedTable)
				assert.False(t, rows.Next())
				return []string{errText(err), errText(rows.Err())}
			})
			assert.Equal(t, direct, bridged)
		})

		t.Run("終わっている ctx では、そのエラーが返り、tx は続けられる", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			rows, err := f.bridge.Query(ctx, "SELECT 1")
			rows.Close()
			require.ErrorIs(t, xerrors.Join(err, rows.Err()), context.Canceled)
			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			require.NoError(t, err)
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
}

func TestBridge_use(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の変換で panic しても、止まらずに伝わり、貸し出しを残さない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			var got any
			require.True(t, finishes(func() {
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
			require.True(t, finishes(func() {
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
			require.True(t, finishes(func() {
				_, err = f.bridge.Exec(context.Background(), "SELECT $1::text",
					injectedArg{func() error { return sqldriver.ErrBadConn }})
			}))
			require.ErrorIs(t, err, sqldriver.ErrBadConn)
			requireReleased(t, f)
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

			_, err = f.bridge.Exec(context.Background(), "SELECT 1")
			require.Error(t, err)
			require.True(t, finishes(func() {
				_ = f.tx.Rollback()
				_ = f.conn.Close()
			}))
			require.Eventually(t, func() bool { return f.db.Stats().AcquiredConns() == 0 }, bridgeWait, 10*time.Millisecond)
			require.NoError(t, f.db.Ping(context.Background()))
		})
	})
}

func TestBridge_usable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の中なら、その tx の pgx の接続を返す", func(t *testing.T) {
			t.Parallel()

			f := openBridge(t, sharedTestDriver(t))
			require.NoError(t, f.conn.Raw(func(dc any) error {
				got, err := f.bridge.usable(dc)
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

			_, err := NewBridge(nil, nil).usable(struct{}{})
			require.ErrorIs(t, err, errBridgeNotPgx)
		})

		t.Run("終わりを告げ忘れても、確定した後の接続では SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Commit())
			require.NoError(t, f.conn.PingContext(context.Background()))
			requireRefusedUnsent(t, f, ErrBridgeEnded)
		})

		t.Run("終わりを告げ忘れても、取り消した後の接続では SQL を送らない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Rollback())
			require.NoError(t, f.conn.PingContext(context.Background()))
			requireRefusedUnsent(t, f, ErrBridgeEnded)
		})

		t.Run("接続を返した後は、pool の別の接続を使わずにエラー", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			require.NoError(t, f.tx.Rollback())
			require.NoError(t, f.conn.Close())
			requireRefusedUnsent(t, f, sql.ErrConnDone)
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

			requireRefusedUnsent(t, f, ErrBridgeRowsOpen)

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
