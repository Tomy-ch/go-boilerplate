// Package main は、pull request の CI の順番を見て、後から始まったものを止め、再開するツール。
//
//	list [-workers N]   開いている pull request を、CI が始まった順に出す（読むだけ）
//	hold <PR>           今の先頭の、終わっていない実行を止める
//	resume <PR>         今の先頭の、取り消された実行を起こす
//
// 認証はホストの gh のものを使うため、ツールランナーではなくホストで実行する。
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

const commandTimeout = 10 * time.Minute

var (
	errUsage  = xerrors.New("❌ usage: ci-queue <list [-workers N] | hold <PR> | resume <PR>>")
	errNumber = xerrors.New("❌ 1 以上の整数で指定してください")
)

func main() {
	log.SetFlags(0)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// 出力が詰まっていても、2 度目の信号で終われるようにする。
	context.AfterFunc(ctx, stop)
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	err := run(ctx, os.Args[1:], github{runner: exec.OS{}, sleep: sleep}, os.Stdout)
	cancel()
	stop()
	if err != nil {
		log.Fatalf("%v", err)
	}
}

func run(ctx context.Context, args []string, gh github, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}

	switch args[0] {
	case "list":
		return runList(ctx, args[1:], gh, out)
	case "hold":
		return runControl(ctx, args[1:], out, controller{github: gh}.hold)
	case "resume":
		return runControl(ctx, args[1:], out, controller{github: gh}.resume)
	default:
		return errUsage
	}
}

func runList(ctx context.Context, args []string, gh github, out io.Writer) error {
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rawWorkers := flags.String("workers", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return errUsage
	}

	workers := 0
	if *rawWorkers != "" {
		var err error
		if workers, err = positive("WORKERS", *rawWorkers); err != nil {
			return err
		}
	}

	queue, err := loadQueue(ctx, gh)
	if err != nil {
		return err
	}

	return queue.write(out, workers)
}

func runControl(ctx context.Context, args []string, out io.Writer, control func(context.Context, int, io.Writer) error) error {
	if len(args) != 1 {
		return errUsage
	}
	number, err := positive("PR", args[0])
	if err != nil {
		return err
	}

	return control(ctx, number, out)
}

func positive(name, raw string) (int, error) {
	number, err := strconv.Atoi(raw)
	if err != nil || number < 1 {
		return 0, xerrors.Wrap(errNumber, name+"="+raw)
	}

	return number, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
