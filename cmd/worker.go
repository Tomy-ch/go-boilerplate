package main

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"go-boilerplate/internal/cli/stopgrace"
	cliworker "go-boilerplate/internal/cli/worker"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di"
)

func newWorkerCommand(run func(context.Context, string) error) *cobra.Command {
	return &cobra.Command{
		Use:   "worker <worker-name>",
		Short: "worker <worker-name> コマンドは、指定された worker を起動します。",
		Long: "worker <worker-name> コマンドは、指定された pull-ack worker を起動します。追加の引数は受け付けません。\n" +
			"例: worker myworker",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd.Context(), args[0])
		},
	}
}

func runWorkerCommand(ctx context.Context, name string) error {
	cfg, err := config.SetUpConfig()
	if err != nil {
		return err
	}
	grace := stopgrace.New(config.NewApplicationConfig(cfg).ShutdownTimeout())

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return cliworker.RunWorkerWith(ctx, name, grace, func() (cliworker.StartFunc, cliworker.StopFunc) {
		start, stopFn := di.RunWorker(cfg, grace)
		return start, cliworker.StopFunc(stopFn)
	})
}
