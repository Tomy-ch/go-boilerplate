package txpoc_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"flag"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	pkgexec "go-boilerplate/pkg/exec"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const hangLimit = 2 * time.Second

var (
	hangMode   = flag.String("txpoc.hang-mode", "", "injection that the hang child runs")
	hangMarker = flag.String("txpoc.hang-marker", "", "file that the hang child writes at the injection point")

	errHangQuery = xerrors.New("queries are not supported")
)

type (
	hangConnector struct{}
	hangDriver    struct{}
	hangConn      struct{}
	hangTx        struct{}
	hangResult    struct {
		reached     bool
		exitedEarly bool
	}
)

func (hangConnector) Connect(context.Context) (driver.Conn, error) { return hangConn{}, nil }

func (hangConnector) Driver() driver.Driver { return hangDriver{} }

func (hangDriver) Open(string) (driver.Conn, error) { return hangConn{}, nil }

func (hangConn) Prepare(string) (driver.Stmt, error) { return nil, errHangQuery }

func (hangConn) Close() error { return nil }

func (hangConn) Begin() (driver.Tx, error) { return hangTx{}, nil }

func (hangTx) Commit() error { return nil }

func (hangTx) Rollback() error { return nil }

func TestPgPoCHangChild(t *testing.T) {
	if *hangMode == "" {
		return
	}
	ctx := context.Background()
	db := sql.OpenDB(hangConnector{})
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	_ = conn.Raw(func(any) error {
		if err := (pkgfs.OS{}).WriteFile(*hangMarker, []byte(*hangMode), 0o600); err != nil {
			return err
		}
		switch *hangMode {
		case "panic":
			panic("injected")
		case "goexit":
			runtime.Goexit()
		case "bad-conn":
			return driver.ErrBadConn
		case "reentry":
			_, err := tx.ExecContext(ctx, "SELECT 1")
			return err
		}
		return nil
	})
}

func runHangChild(t *testing.T, mode string) hangResult {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "reached")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_, _ = pkgexec.OS{}.Output(ctx, ".", nil, flag.CommandLine.Name(), []string{
			"-test.run=^TestPgPoCHangChild$", "-test.timeout=60s",
			"-txpoc.hang-mode=" + mode, "-txpoc.hang-marker=" + marker,
		})
	}()

	var res hangResult
	deadline := time.After(30 * time.Second)
	for !res.reached {
		select {
		case <-exited:
			res.exitedEarly = true
		case <-deadline:
			return res
		case <-time.After(10 * time.Millisecond):
		}
		_, err := pkgfs.OS{}.ReadFile(marker)
		res.reached = err == nil
		if res.exitedEarly {
			return res
		}
	}
	select {
	case <-exited:
		res.exitedEarly = true
	case <-time.After(hangLimit):
		cancel()
		<-exited
	}
	return res
}

func requireHang(t *testing.T, mode string) {
	t.Helper()
	res := runHangChild(t, mode)
	stoppedBy := "exit"
	if res.reached && !res.exitedEarly {
		stoppedBy = "deadline"
	}
	recordPg(t, "PG-R04/"+mode, pgverify.Record{
		Reached: res.reached, Form: "none",
		Observed: map[string]any{"reachedInjection": res.reached, "exitedEarly": res.exitedEarly, "stoppedBy": stoppedBy},
	})
}

func TestPgPoCHang(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注入の後に終わる子プロセスは、停止と数えない", func(t *testing.T) {
			t.Parallel()
			require.Equal(t, hangResult{reached: true, exitedEarly: true}, runHangChild(t, "none"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消しをしない panic は戻らない", func(t *testing.T) {
			t.Parallel()
			requireHang(t, "panic")
		})

		t.Run("取り消しをしない Goexit は戻らない", func(t *testing.T) {
			t.Parallel()
			requireHang(t, "goexit")
		})

		t.Run("取り消しをしない ErrBadConn は戻らない", func(t *testing.T) {
			t.Parallel()
			requireHang(t, "bad-conn")
		})

		t.Run("コールバックの中で同じ tx を使うと戻らない", func(t *testing.T) {
			t.Parallel()
			requireHang(t, "reentry")
		})
	})
}
