package main

import (
	"context"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go-boilerplate/internal/cli/job"
	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di"
	"go-boilerplate/pkg/xerrors"
)

var errJobNameRequired = xerrors.New("ジョブ名を指定してください")

func newJobCommand(run func(context.Context, string, []string, time.Duration) error) *cobra.Command {
	var timeout time.Duration

	cmd := &cobra.Command{
		Use:   "job <job-name> [args...]",
		Short: "job <job-name> [args...] コマンドは、指定されたジョブを実行します。",
		Long: "job <job-name> [args...] コマンドは、指定されたジョブを実行します。ジョブ名と引数を指定して実行してください。\n" +
			"例: job <job-name> --timeout 30s",
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlagsHandling: pflag.PassUnknownFlagToArgs},
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return errJobNameRequired
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd.Context(), args[0], args[1:], timeout)
		},
	}

	cmd.Flags().DurationVar(&timeout, "timeout", 0, "job execution timeout duration (e.g., 30s, 1m)")

	return cmd
}

func runJobCommand(ctx context.Context, name string, args []string, timeout time.Duration) error {
	cfg, err := config.SetUpConfig()
	if err != nil {
		return err
	}
	grace := stopgrace.New(config.NewApplicationConfig(cfg).ShutdownTimeout())

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return job.RunJobWith(ctx, name, args, timeout, grace, func() (job.StartFunc, job.StopFunc) {
		start, stopFn := di.RunJob(cfg, grace)
		return job.StartFunc(start), job.StopFunc(stopFn)
	})
}
