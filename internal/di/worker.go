package di

import (
	"context"

	"go.uber.org/fx"

	"go-boilerplate/internal/cli/stopgrace"
	cliworker "go-boilerplate/internal/cli/worker"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/shutdowner"
	"go-boilerplate/internal/di/worker/hook"
	"go-boilerplate/internal/logging"
	workerboundary "go-boilerplate/internal/usecase/boundary/worker"
)

// NewWorkerCore は、worker 実行用の fx.App を構成する fx.Option を返します。
// grace は、プロセスの停止の猶予です（[hook.StopGrace]）。
func NewWorkerCore(cfg *config.Config, grace hook.StopGrace) fx.Option {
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
		module.WorkerModule(grace),
	)
}

// RunWorker は、worker 実行用の開始関数・停止関数を生成して返します。
// 起動と、起動に失敗した後の片付けは、grace の期限で打ち切ります。
// 起動の途中で停止を求められ、engine を起動せずに片付いたときは、start の返すチャンネルに nil が届きます。
// 起動を終えていなければ、stop は何もしません。start と stop は同じ goroutine から順に呼びます。
// DI グラフの構築に失敗した場合、返す start／stop はいずれもその構築エラーを返します。
func RunWorker(cfg *config.Config, grace *stopgrace.Grace) (cliworker.StartFunc, StopFunc) {
	var (
		state  workerboundary.State
		logger logging.Logger
	)

	app := fx.New(
		NewWorkerCore(cfg, grace),
		fx.StopTimeout(config.NewApplicationConfig(cfg).ShutdownTimeout()),
		fx.Populate(&state, &logger),
		fx.WithLogger(NewFxEventLogger),
	)

	return newWorkerFuncs(app, grace, state, logger)
}

// newWorkerFuncs は、構築済みの app から、[RunWorker] の契約を持つ開始関数・停止関数を組み立てます。
func newWorkerFuncs(
	app *fx.App, grace *stopgrace.Grace, state workerboundary.State, logger logging.Logger,
) (cliworker.StartFunc, StopFunc) {
	started := false

	start := func(ctx context.Context, name string) <-chan error {
		// RunJob と同じく、fx.Populate が nil を残す構築失敗を logger 参照より先に返す。
		if err := app.Err(); err != nil {
			return failClosedChan(err)
		}

		l := logger.Named("worker.RunWorker").CallerSkip(callSkip)
		done := make(chan error, 1)
		state.Set(name, done)

		var err error
		if started, err = grace.Start(ctx, app.Start); err != nil {
			l.Error(
				ctx,
				"failed to start worker application",
				logging.String(logging.WorkerNameKey, name),
				logging.Error(logging.ErrorKey, err),
			)
			return failClosedChan(err)
		}
		if !started {
			l.Info(ctx, "worker startup stopped by request", logging.String(logging.WorkerNameKey, name))
			return failClosedChan(nil)
		}

		l.Info(ctx, "worker started", logging.String(logging.WorkerNameKey, name))
		return done
	}

	stop := func(ctx context.Context) error {
		// start と同じく、構築失敗時は nil の logger を参照せずに構築エラーを返す。
		if err := app.Err(); err != nil {
			return err
		}
		// 期限切れで戻った後は、Fx の起動の goroutine がまだ動いていることがあり、Stop と競合する。
		if !started {
			return nil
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
