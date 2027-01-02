// Package main は、outbox relay が起動し、SIGTERM で正常に止まるかを確かめるツール。
//
//	relay-boot-check <実行ファイル> <チャネル>
//
// 起動と停止は、internal/di/fx_event_logger.go が出すログの文言で見分ける。文言を変えるときは、ここも合わせる。
// relay の出力は、結果によらず標準出力へ出す。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	// exitUsage は、使い方の誤りを表す終了コード。
	exitUsage = 2
	// startTimeout は、起動を終えるまでを待つ上限。
	startTimeout = 90 * time.Second
	// pollInterval は、起動を終えたかを確かめる間隔。
	pollInterval = 200 * time.Millisecond
	// settleTime は、起動の直後に終わる異常を見つけるため、SIGTERM を送る前に動き続けるのを確かめる時間。
	settleTime = 2 * time.Second
	// stopTimeout は、SIGTERM から終了までを待つ上限。アプリの停止の猶予（APP_SHUTDOWN_TIMEOUT）の既定より長くする。
	stopTimeout = 75 * time.Second

	startedMessage = "Application started"
	stoppedMessage = "Application stopped"
)

var (
	// errExitedEarly は、SIGTERM を送る前に relay が終わったことを表す。
	errExitedEarly = xerrors.New("the relay exited before SIGTERM")
	// errNeverStarted は、待つ間に起動を終えなかったことを表す。
	errNeverStarted = xerrors.New("'" + startedMessage + "' never appeared (DI construction or an OnStart hook is stuck)")
	// errStoppedEarly は、SIGTERM を送る前に fx の停止が終わったことを表す。
	errStoppedEarly = xerrors.New("the relay shut down through the fx lifecycle before SIGTERM")
	// errNeverStopped は、SIGTERM の後、待つ間に終わらなかったことを表す。
	errNeverStopped = xerrors.New("the relay did not exit after SIGTERM")
	// errNoStopMessage は、fx の停止を経ずに終わったことを表す。
	errNoStopMessage = xerrors.New("the relay did not shut down through the fx lifecycle")
	// errStopStatus は、SIGTERM の後、0 以外で終わったことを表す。
	errStopStatus = xerrors.New("the relay exited non-zero on SIGTERM")
)

// bootCheck は、待つ時間の設定。
type bootCheck struct {
	startTimeout time.Duration
	pollInterval time.Duration
	settleTime   time.Duration
	stopTimeout  time.Duration
}

type exitResult struct {
	err error
}

func newBootCheck() bootCheck {
	return bootCheck{startTimeout: startTimeout, pollInterval: pollInterval, settleTime: settleTime, stopTimeout: stopTimeout}
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run は、args の実行ファイルとチャネルで relay を確かめ、プロセスの終了コードを返します。
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 { //nolint:mnd // 実行ファイルとチャネルの 2 つ
		_, _ = fmt.Fprintln(stderr, "usage: relay-boot-check <binary> <channel>")

		return exitUsage
	}

	dir, err := os.MkdirTemp("", "relay-boot-check-")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	logPath := filepath.Join(dir, "relay.log")
	bootErr := newBootCheck().boot(ctx, logPath, args[0], "outbox-relay", "--channel="+args[1])

	output, _ := os.ReadFile(logPath) //nolint:gosec // logPath はこのツールが作る一時フォルダの中
	_, _ = fmt.Fprintf(stdout, "----- relay output -----\n%s\n------------------------\n", strings.TrimRight(string(output), "\n"))

	if bootErr != nil {
		_, _ = fmt.Fprintln(stderr, "FAIL: "+bootErr.Error())

		return 1
	}

	_, _ = fmt.Fprintf(stdout, "OK: the %s relay booted (DI / DB constructed) and shut down cleanly\n", args[1])

	return 0
}

// boot は、command を起動し、起動を終えて動き続けていれば SIGTERM で止めます。出力は logPath へ書かせます。
// どちらかが期待どおりでなければエラーを返します。結果によらず、返るときにはプロセスは終わっています。
func (c bootCheck) boot(ctx context.Context, logPath string, command ...string) error {
	log, err := os.Create(logPath) //nolint:gosec // logPath は呼び出し元が作る一時フォルダの中
	if err != nil {
		return xerrors.Wrap(err, "create relay log")
	}
	defer func() { _ = log.Close() }()

	cmd := exec.CommandContext(ctx, command[0], command[1:]...) //nolint:gosec // 走らせるコマンドは、workflow かテストが決める
	cmd.Stdout = log
	cmd.Stderr = log

	if err := cmd.Start(); err != nil {
		return xerrors.Wrap(err, "start relay")
	}

	exited := make(chan exitResult, 1)
	go func() { exited <- exitResult{err: cmd.Wait()} }()

	if err := c.waitStarted(logPath, exited); err != nil {
		if !xerrors.Is(err, errExitedEarly) {
			_ = cmd.Process.Kill()
			<-exited
		}

		return err
	}

	if err := c.stop(cmd.Process, exited); err != nil {
		return err
	}

	if !logged(logPath, stoppedMessage) {
		return errNoStopMessage
	}

	return nil
}

// waitStarted は、起動を終えたログが出て、その後も settleTime の間、停止のログを出さずに動き続けるのを待ちます。
// その前に exited へ結果が届くか、起動の上限を過ぎた後の読み取りにもログが無ければ、エラーを返します。
func (c bootCheck) waitStarted(logPath string, exited <-chan exitResult) error {
	deadline := time.After(c.startTimeout)

	for expired := false; !logged(logPath, startedMessage); {
		if expired {
			return errNeverStarted
		}

		select {
		case <-exited:
			return errExitedEarly
		case <-deadline:
			expired = true
		case <-time.After(c.pollInterval):
		}
	}

	select {
	case <-exited:
		return errExitedEarly
	case <-time.After(c.settleTime):
	}

	if logged(logPath, stoppedMessage) {
		return errStoppedEarly
	}

	return nil
}

// stop は、process に SIGTERM を送って終わるのを待ちます。待つ上限を過ぎたら強制終了します。
func (c bootCheck) stop(process *os.Process, exited <-chan exitResult) error {
	if err := process.Signal(syscall.SIGTERM); err != nil {
		return xerrors.Wrap(errExitedEarly, err.Error())
	}

	select {
	case result := <-exited:
		if result.err != nil {
			return xerrors.Wrap(errStopStatus, result.err.Error())
		}

		return nil
	case <-time.After(c.stopTimeout):
		_ = process.Kill()
		<-exited

		return errNeverStopped
	}
}

// logged は、logPath に message が書かれているかを返します。
func logged(logPath, message string) bool {
	output, err := os.ReadFile(logPath) //nolint:gosec // logPath は呼び出し元が作る一時フォルダの中

	return err == nil && strings.Contains(string(output), message)
}
