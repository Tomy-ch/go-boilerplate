package di

import (
	"context"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/job/hook"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/shutdowner"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/job"

	"go.uber.org/fx"
)

// callSkip は Named().CallerSkip() で飛ばすフレーム数。newJobFuncs / newWorkerFuncs のクロージャと
// [NewFxEventLogger] が同じ値を共有するため、いずれかの呼び出し段数を変えると見直しが必要。
const callSkip = 1

type (
	// StartFunc は、実行対象を起動して完了通知チャネルを返す関数の型です。返却チャネルは実行終了時に error（成功時 nil）を送信した後クローズされます。DI グラフの構築失敗および起動失敗のときは専用の閉じ済みチャネルで直接エラーを返します。
	StartFunc func(ctx context.Context, name string, args []string) <-chan error
	// StopFunc は、実行対象の停止関数の型を表します。
	StopFunc func(ctx context.Context) error
)

// failClosedChan は、err を 1 件送信したうえでクローズ済みのチャネルを返します。
// 共有の done チャネルは lifecycle hook の goroutine が送信・クローズを所有するため、
// start が自前で失敗を返す経路では二重送信・二重クローズを避けて専用チャネルを使います。
func failClosedChan(err error) <-chan error {
	ch := make(chan error, 1)
	ch <- err
	close(ch)

	return ch
}

// NewJobCore は、ジョブ実行用の fx.App を構成する fx.Option を返します。
// grace は、プロセスの停止の猶予です（[hook.StopGrace]）。
func NewJobCore(cfg config.Config, grace hook.StopGrace) fx.Option {
	return fx.Options(
		// Shutdowner Module
		shutdowner.Module(),
		// Lifecycle Module
		lifecycle.Module(),
		// Common Module
		module.ConfigModule(cfg),
		module.LoggingModule(),
		module.ObservabilityModule(),
		module.DatabaseModule(),
		module.SystemModule(),
		// DDD Modules
		module.InfrastructureModule(),
		module.UsecaseModule(),
		// Job Module
		module.JobModule(grace),
		// Realtime Delivery の機構 job。Realtime を落とす場合はこの 1 行を外す。
		module.RealtimeCleanupModule(),
	)
}

// RunJob は、ジョブ実行用の開始関数・停止関数を生成して返します。
// start に渡す ctx の終了は停止の求めとして扱い、起動と、起動をやめた後の片付けは、grace の期限で打ち切ります。
// 起動の途中で停止を求められ、ジョブを開始せずに片付いたときは、start の返すチャネルに context.Canceled が届きます。
// 起動を終えていなければ、stop は何もしません。start と stop は同じ goroutine から順に呼びます。
// DI グラフの構築に失敗した場合、返す start／stop はいずれもその構築エラーを返します。
func RunJob(cfg config.Config, grace *stopgrace.Grace) (StartFunc, StopFunc) {
	var (
		state  job.State
		logger logging.Logger
		osCfg  config.OperatingSystemConfig
	)

	app := fx.New(
		NewJobCore(cfg, grace),
		fx.StopTimeout(config.NewApplicationConfig(cfg).ShutdownTimeout()),
		fx.Populate(&state, &logger, &osCfg),
		fx.WithLogger(NewFxEventLogger),
	)

	// fx.Populate は、構築に失敗すると state と logger を nil のまま残す。
	if err := app.Err(); err != nil {
		return func(context.Context, string, []string) <-chan error { return failClosedChan(err) },
			func(context.Context) error { return err }
	}

	return newJobFuncs(app, grace, state, logger, osCfg)
}

// newJobFuncs は、構築済みの app から、[RunJob] の契約を持つ開始関数・停止関数を組み立てます。
func newJobFuncs(
	app *fx.App, grace *stopgrace.Grace, state job.State, logger logging.Logger, osCfg config.OperatingSystemConfig,
) (StartFunc, StopFunc) {
	started := false

	start := func(ctx context.Context, name string, args []string) <-chan error {
		l := logger.Named("job.RunJob").CallerSkip(callSkip)
		done := make(chan error, 1)
		state.Set(name, args, done)

		var err error
		started, err = grace.Start(ctx, app.Start)

		fields := append(jobEventFields(logging.EventTypeStart, osCfg.TimeZone()),
			logging.String(logging.JobNameKey, name),
			logging.Strings(logging.JobArgsKey, args),
		)
		if err != nil {
			l.Error(ctx, "failed to start job application", append(fields, logging.Error(logging.JobErrorKey, err))...)

			return failClosedChan(err)
		}
		if !started {
			l.Info(ctx, "job startup stopped by request", fields...)

			return failClosedChan(context.Canceled)
		}

		l.Info(ctx, "job started", fields...)

		return done
	}

	stop := func(ctx context.Context) error {
		// 期限切れで戻った後は、Fx の起動の goroutine がまだ動いていることがあり、Stop と競合する。
		if !started {
			return nil
		}

		l := logger.Named("job.RunJob").CallerSkip(callSkip)
		if err := app.Stop(ctx); err != nil {
			fields := append(jobEventFields(logging.EventTypeEnd, osCfg.TimeZone()),
				logging.Error(logging.JobErrorKey, err),
			)
			l.Error(ctx, "failed to stop job application", fields...)
			return err
		}

		l.Info(ctx, "job application finished", jobEventFields(logging.EventTypeEnd, osCfg.TimeZone())...)
		return nil
	}

	return start, stop
}

// jobEventFields は、ジョブ起動／停止ログ共通のイベントフィールド（種別・発生時刻・TZ）を返します。
func jobEventFields(eventType, tz string) []*logging.Field {
	return []*logging.Field{
		logging.String(logging.EventTypeKey, eventType),
		logging.Time(logging.EventAtKey, time.Now()),
		logging.String(logging.EventTzKey, tz),
	}
}
