// Package main は、コマンドを時間の上限つきで走らせ、そのプロセスグループを残さずに終わるツール。
//
//	bounded-run <上限> <コマンド> [引数...]
//
// 上限は time.ParseDuration の形で書く。コマンドの終了コードをそのまま返し、上限で止めたら 124 を、ほかのシグナルで終わったら 1 を返す。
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
// どう終わっても、コマンドのプロセスグループに残ったものは強制終了します。別のグループへ移った子孫は残ります。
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

	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}

	// ctx が止めるのは直接の子だけなので、残りは組ごと止める。結果は ProcessState から読む。
	_ = cmd.Wait()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)

	if code := cmd.ProcessState.ExitCode(); code >= 0 {
		return code
	}

	if xerrors.Is(ctx.Err(), context.DeadlineExceeded) {
		_, _ = fmt.Fprintf(stderr, "FAIL: timed out after %s: %s\n", limit, strings.Join(args[1:], " "))

		return exitTimeout
	}

	return 1
}
