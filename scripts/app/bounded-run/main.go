// Package main は、コマンドを時間の上限つきで走らせ、その子孫のプロセスを残さずに終わるツール。
//
//	bounded-run <上限> <コマンド> [引数...]
//
// 上限は time.ParseDuration の形で書く。コマンドの終了コードをそのまま返し、上限を過ぎたら 124 を返す。
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	// exitUsage は、使い方の誤りを表す終了コード。
	exitUsage = 2
	// exitTimeout は、上限を過ぎたことを表す終了コード。
	exitTimeout = 124
	// minArgs は、上限とコマンドの 2 つ。
	minArgs = 2
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run は、args のコマンドを走らせ、プロセスの終了コードを返します。
// 上限を過ぎるか、中断の合図を受けたら、コマンドを子孫ごと強制終了します。
func run(ctx context.Context, args []string, stdout, stderr *os.File) int {
	if len(args) < minArgs {
		_, _ = fmt.Fprintln(stderr, "usage: bounded-run <limit> <command> [args...]")

		return exitUsage
	}

	limit, err := time.ParseDuration(args[0])
	if err != nil || limit <= 0 {
		_, _ = fmt.Fprintln(stderr, "usage: bounded-run <limit> <command> [args...]: the limit must be a positive duration")

		return exitUsage
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	cmd := exec.CommandContext(ctx, args[1], args[2:]...) //nolint:gosec // 走らせるコマンドは、呼び出し元が決める
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	killGroup := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = killGroup

	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}

	err = cmd.Wait()
	_ = killGroup() // 先に終わったコマンドが残した子を止める

	if err != nil && xerrors.Is(ctx.Err(), context.DeadlineExceeded) {
		_, _ = fmt.Fprintf(stderr, "FAIL: timed out after %s: %s\n", limit, strings.Join(args[1:], " "))

		return exitTimeout
	}

	return exitStatus(err)
}

// exitStatus は、コマンドの結果を終了コードに直します。シグナルで終わったなら 1 を返します。
func exitStatus(err error) int {
	if err == nil {
		return 0
	}

	var exitErr *exec.ExitError
	if xerrors.As(err, &exitErr) && exitErr.ExitCode() > 0 {
		return exitErr.ExitCode()
	}

	return 1
}
