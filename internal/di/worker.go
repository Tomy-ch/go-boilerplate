package di

import (
	"context"

	"go.uber.org/fx"

	cliworker "go-boilerplate/internal/cli/worker"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/shutdowner"
	"go-boilerplate/internal/logging"
	workerboundary "go-boilerplate/internal/usecase/boundary/worker"
)

// NewWorkerCore は、worker 実行用の fx.App を構成する fx.Option を返します。
func NewWorkerCore(cfg *config.Config) fx.Option {
	return fx.Options(
		shutdowner.Module(),
		lifecycle.Module(),
		module.ConfigModule(cfg),
		module.LoggingModule(),
		module.ObservabilityModule(),
		module.DatabaseModule(),
		module.SystemModule(),
		module.InfrastructureModule(),
		module.UsecaseModule(),
		module.WorkerModule(),
	)
}

// RunWorker は、worker 実行用の開始関数・停止関数を生成して返します。
// DI グラフの構築に失敗した場合、返す start／stop はいずれもその構築エラーを返します。
func RunWorker(cfg *config.Config) (cliworker.StartFunc, StopFunc) {
	var (
		state  workerboundary.State
		logger logging.Logger
	)

	app := fx.New(
		NewWorkerCore(cfg),
		fx.StopTimeout(config.NewApplicationConfig(cfg).ShutdownTimeout()),
		fx.Populate(&state, &logger),
		fx.WithLogger(NewFxEventLogger),
	)

	start := func(ctx context.Context, name string) <-chan error {
		// RunJob と同じく、fx.Populate が nil を残す構築失敗を logger 参照より先に返す。
		if err := app.Err(); err != nil {
			return failClosedChan(err)
		}

		l := logger.Named("worker.RunWorker").CallerSkip(callSkip)
		done := make(chan error, 1)
		state.Set(name, done)

		if err := app.Start(ctx); err != nil {
			l.Error(
				ctx,
				"failed to start worker application",
				logging.String(logging.WorkerNameKey, name),
				logging.Error(logging.ErrorKey, err),
			)
			return failClosedChan(err)
		}

		l.Info(ctx, "worker started", logging.String(logging.WorkerNameKey, name))
		return done
	}

	stop := func(ctx context.Context) error {
		// start と同じく、構築失敗時は nil の logger を参照せずに構築エラーを返す。
		if err := app.Err(); err != nil {
			return err
		}

		l := logger.Named("worker.RunWorker").CallerSkip(callSkip)
		if err := app.Stop(ctx); err != nil {
			l.Error(ctx, "failed to stop worker application", logging.Error(logging.ErrorKey, err))
			return err
		}
		l.Info(ctx, "worker application finished")
		return nil
	}

	return start, stop
}
