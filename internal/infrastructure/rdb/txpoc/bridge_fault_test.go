package txpoc_test

import (
	"context"
	sqldriver "database/sql/driver"
	"flag"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	pkgexec "go-boilerplate/pkg/exec"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bridgeReentryMode = "bridge-reentry"
	bridgeFaultLimit  = 20 * time.Second
	bridgeFaultStuck  = 6 * bridgeFaultLimit
	bridgeArgSQL      = "SELECT $1::text"
)

// bridgeArg は、橋渡しが接続を持っている間に、引数の変換として呼ばれます。
type bridgeArg func() error

type bridgeFault struct {
	err       error
	recovered any
	returned  bool
	pid       int
	nextPID   int
}

func (a bridgeArg) Value() (sqldriver.Value, error) { return "", a() }

// stopIfStuck は、後始末まで含めて試験が止まったら、試験のプロセスを終わらせます。
// 接続のロックを待つ処理は ctx でも後始末でも止められず、試験の goroutine の panic は後始末を先に実行するためです。
func stopIfStuck(t *testing.T) {
	t.Helper()
	name := t.Name()
	timer := time.AfterFunc(bridgeFaultStuck, func() { panic("止まったまま終わらない: " + name) })
	t.Cleanup(func() { timer.Stop() })
}

// runBridgeFault は、次の tx が別の空いた接続で成功しないように、pool の上限を 1 本にします。
func runBridgeFault(t *testing.T, fault func(ctx context.Context, q driver.DBTX) error) bridgeFault {
	t.Helper()
	stopIfStuck(t)
	e := newBridgeEnv(t, envOptions{maxConns: 1, maxAttempts: 1})
	key := uniqueKey(t)

	var got bridgeFault
	unblock := make(chan func(), 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { got.recovered = recover() }()
		got.err = e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
			unblock <- func() { txpoc.CancelBorrowed(ctx) }
			if err := newClaimKey(ctx, key); err != nil {
				return err
			}
			if err := e.oldInsertOutbox(ctx, key); err != nil {
				return err
			}
			q := driver.New(ctx, e.measured)
			if err := q.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&got.pid); err != nil {
				return err
			}
			return fault(ctx, q)
		}))
		got.returned = true
	}()
	select {
	case <-done:
	case <-time.After(bridgeFaultLimit):
		select {
		case cancel := <-unblock:
			cancel()
		default:
		}
		<-done
		require.Fail(t, "Do が期限の中で終わらない")
	}
	require.NotZero(t, got.pid, "fault に届いていない")

	require.Eventually(t, func() bool { return e.acquiredConns() == 0 }, bridgeFaultLimit, hangPoll)
	e.requireBoth(t, key, 0)
	next, cancel := context.WithTimeout(context.Background(), bridgeFaultLimit)
	defer cancel()
	require.NoError(t, e.mgr.Do(next, txpoc.Bridged(func(ctx context.Context) error {
		if err := driver.New(ctx, e.measured).QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&got.nextPID); err != nil {
			return err
		}
		return e.oldInsertOutbox(ctx, key)
	})))
	assert.Equal(t, 1, e.outboxRows(t, key))
	return got
}

func TestBridgeFault(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("橋渡しの中の panic は、止まらずに Do の外へ伝わる", func(t *testing.T) {
			t.Parallel()

			got := runBridgeFault(t, func(ctx context.Context, q driver.DBTX) error {
				_, err := q.Exec(ctx, bridgeArgSQL, bridgeArg(func() error { panic("injected") }))
				return err
			})
			assert.Equal(t, "injected", got.recovered)
		})

		t.Run("橋渡しの中で goroutine が終わっても、止まらない", func(t *testing.T) {
			t.Parallel()

			reached := false
			got := runBridgeFault(t, func(ctx context.Context, q driver.DBTX) error {
				_, err := q.Exec(ctx, bridgeArgSQL, bridgeArg(func() error {
					reached = true
					runtime.Goexit()
					return nil
				}))
				return err
			})
			assert.True(t, reached)
			assert.False(t, got.returned)
			assert.Nil(t, got.recovered)
		})

		t.Run("橋渡しの中の ErrBadConn は、止まらずに返る", func(t *testing.T) {
			t.Parallel()

			got := runBridgeFault(t, func(ctx context.Context, q driver.DBTX) error {
				_, err := q.Exec(ctx, bridgeArgSQL, bridgeArg(func() error { return sqldriver.ErrBadConn }))
				return err
			})
			require.ErrorIs(t, got.err, sqldriver.ErrBadConn)
		})

		t.Run("tx の途中で接続が切れても止まらず、切れた接続は次の tx に使われない", func(t *testing.T) {
			t.Parallel()

			got := runBridgeFault(t, func(ctx context.Context, q driver.DBTX) error {
				_, err := q.Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())")
				return err
			})
			requireSQLState(t, got.err, "57P01")
			assert.NotEqual(t, got.pid, got.nextPID)
		})

		t.Run("引数の変換から同じ tx を使うと、戻らない", func(t *testing.T) {
			t.Parallel()

			marker := filepath.Join(t.TempDir(), "reached")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			exited := make(chan struct{})
			var exitErr error
			go func() {
				defer close(exited)
				_, exitErr = pkgexec.OS{}.Output(ctx, ".", nil, flag.CommandLine.Name(), []string{
					"-test.run=^TestBridgeHangChild$", "-test.timeout=60s",
					"-txpoc.hang-mode=" + bridgeReentryMode, "-txpoc.hang-marker=" + marker,
				})
			}()
			reached := waitForMarker(marker, exited)
			blocked := reached && waitForMarker(marker+hangBlockedSuffix, exited)
			cancel()
			<-exited
			assert.True(t, reached)
			assert.True(t, blocked)
			assert.True(t, stoppedByKill(exitErr))
		})
	})
}

func TestBridgeHangChild(t *testing.T) {
	t.Parallel()
	if *hangMode != bridgeReentryMode {
		return
	}
	ctx := context.Background()
	dbCfg, osCfg, connCfg := testConfigs(t)
	db, err := driver.NewDB(dbCfg, osCfg, connCfg)
	require.NoError(t, err)
	sqlDB, err := driver.OpenSharedSQLDB(db)
	require.NoError(t, err)
	conn, err := sqlDB.Conn(ctx)
	require.NoError(t, err)
	txCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	tx, err := conn.BeginTx(txCtx, nil)
	require.NoError(t, err)

	_, _ = driver.NewBridge(conn, cancel).Exec(ctx, bridgeArgSQL, bridgeArg(func() error {
		if err := (pkgfs.OS{}).WriteFile(*hangMarker, []byte(*hangMode), 0o600); err != nil {
			return err
		}
		time.AfterFunc(hangLimit, func() {
			if blockedStack(func(stack string) bool { return strings.Contains(stack, "database/sql.(*Conn).Raw(") }) {
				_ = pkgfs.OS{}.WriteFile(*hangMarker+hangBlockedSuffix, []byte(*hangMode), 0o600)
			}
		})
		_, err := tx.ExecContext(ctx, "SELECT 1")
		return err
	}))
}
