package txpoc_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"flag"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	pkgexec "go-boilerplate/pkg/exec"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	hangLimit         = 2 * time.Second
	hangWait          = 30 * time.Second
	hangPoll          = 10 * time.Millisecond
	hangBlockedSuffix = ".blocked"
	exitCodeSignaled  = -1
)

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
		blocked     bool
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

// blockedIn は、関数 names をすべて呼び出しの途中に持ち、sync の待ちに入っている goroutine があるかを返します。
func blockedIn(names ...string) bool {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for ; n == len(buf); n = runtime.Stack(buf, true) {
		buf = make([]byte, 2*len(buf))
	}
	for g := range strings.SplitSeq(string(buf[:n]), "\n\n") {
		head, _, _ := strings.Cut(g, "\n")
		if strings.Contains(head, "[sync.") && !slices.ContainsFunc(names, func(name string) bool { return !strings.Contains(g, name+"(") }) {
			return true
		}
	}
	return false
}

func TestPgPoCHangChild(t *testing.T) {
	t.Parallel()
	if *hangMode == "" {
		return
	}
	ctx := context.Background()
	db := sql.OpenDB(hangConnector{})
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	time.AfterFunc(hangLimit, func() {
		if blockedIn("database/sql.(*Conn).Raw") {
			_ = pkgfs.OS{}.WriteFile(*hangMarker+hangBlockedSuffix, []byte(*hangMode), 0o600)
		}
	})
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
	exited := make(chan struct{})
	var exitErr error
	go func() {
		defer close(exited)
		_, exitErr = pkgexec.OS{}.Output(ctx, ".", nil, flag.CommandLine.Name(), []string{
			"-test.run=^TestPgPoCHangChild$", "-test.timeout=60s",
			"-txpoc.hang-mode=" + mode, "-txpoc.hang-marker=" + marker,
		})
	}()
	reached := waitForMarker(marker, exited)
	blocked := reached && waitForMarker(marker+hangBlockedSuffix, exited)
	cancel()
	<-exited
	return hangResult{reached: reached, blocked: blocked, exitedEarly: !stoppedByKill(exitErr)}
}

// stoppedByKill は、子が自分で終わったのではなく、親が止めたために終わったかを返します。
func stoppedByKill(err error) bool {
	var exit interface{ ExitCode() int }
	return xerrors.As(err, &exit) && exit.ExitCode() == exitCodeSignaled
}

// waitForMarker は、子が印を書くか、終わるか、hangWait が過ぎるまで待ち、印があるかを返します。
func waitForMarker(path string, exited <-chan struct{}) bool {
	deadline := time.After(hangWait)
	for {
		if _, err := (pkgfs.OS{}).ReadFile(path); err == nil {
			return true
		}
		select {
		case <-exited:
			_, err := pkgfs.OS{}.ReadFile(path)
			return err == nil
		case <-deadline:
			return false
		case <-time.After(hangPoll):
		}
	}
}

func requireHang(t *testing.T, mode string) {
	t.Helper()
	res := runHangChild(t, mode)
	stoppedBy := "exit"
	if res.blocked && !res.exitedEarly {
		stoppedBy = "deadline"
	}
	recordPg(t, "PG-R04/"+mode, pgverify.Record{
		Reached: res.reached && res.blocked, Form: "none",
		Observed: map[string]any{"reachedInjection": res.reached, "exitedEarly": res.exitedEarly, "stoppedBy": stoppedBy},
	})
}

func TestPgPoCHang(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注入の後に終わる子プロセスは、停止と数えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, hangResult{reached: true, exitedEarly: true}, runHangChild(t, "none"))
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
