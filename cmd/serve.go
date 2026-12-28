package main

import (
	"context"
	"os/signal"
	"syscall"

	"go-boilerplate/internal/cli/server"
	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di"
	"go-boilerplate/internal/logging"

	"github.com/spf13/cobra"
)

// newServeCommand は、サーバーを起動するためのコマンドを生成します。
func newServeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "サーバーを起動します。",
		Long:  "このコマンドは、アプリケーションのサーバーを起動します。",
		RunE:  serveRun,
	}
}

// serveRun は server.RunServer への薄い委譲殻です。
func serveRun(_ *cobra.Command, _ []string) error {
	cfg, err := config.SetUpConfig()
	if err != nil {
		return err
	}
	appCfg := config.NewApplicationConfig(cfg)
	mtcCfg := config.NewMetricsConfig(cfg)

	level, err := logging.ParseLevel(appCfg.LogLevel())
	if err != nil {
		return err
	}
	logger := logging.NewJSONLogger(level, logging.LevelError(), nil)

	ctx, stop := signal.NotifyContext(
		context.Background(),
		syscall.SIGINT,
		syscall.SIGTERM,
	)
	defer stop()

	stopMetrics := server.StartMetricsAndResolveStop(appCfg, func() (func(), func(context.Context)) {
		return server.NewMetricsServer(mtcCfg, logger)
	})

	grace := stopgrace.New(appCfg.ShutdownTimeout())
	app := di.NewApplicationCore(cfg, grace)
	startApp, stopApp := di.NewApplicationServer(app)

	return server.RunServer(ctx, grace, server.AppFuncs{Start: startApp, Stop: stopApp, StopMetrics: stopMetrics})
}
