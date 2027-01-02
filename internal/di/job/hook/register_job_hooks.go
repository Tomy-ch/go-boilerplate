// Package hook は、ジョブのライフサイクルフックを提供します。
package hook

import (
	"context"
	"time"

	"go-boilerplate/internal/config"

	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/job"
)

const loggerName = "job.Hooks"

// StopGrace は、プロセスの停止の猶予のうち、ジョブの起動が使う部分です。
type StopGrace interface {
	// StopRequested は、停止を求められていれば、ジョブを開始せずに片付ける理由を返します。求められていなければ nil です。
	StopRequested() error
}

// RegisterJobHooks は、起動時にジョブを開始し、停止時に実行 context をキャンセルして
// 停止の猶予の範囲で完了を待つフックを登録します。開始の直前に停止を求められていれば、ジョブを開始せず、その理由を返します。
func RegisterJobHooks(
	reg lifecycle.Registrar,
	runner job.Runner,
	logger logging.Logger,
	osCfg config.OperatingSystemConfig,
	state job.State,
	grace StopGrace,
) {
	lifecycle.SupervisedRunner{
		OnStartAux: func(context.Context) error { return grace.StopRequested() },
		Body:       func(ctx context.Context) { runSelectedJob(ctx, runner, logger, osCfg, state) },
	}.Register(reg)
}

func runSelectedJob(
	jobCtx context.Context,
	runner job.Runner,
	logger logging.Logger,
	osCfg config.OperatingSystemConfig,
	state job.State,
) {
	name, args, done := state.Snapshot()
	if done == nil {
		logger.Named(loggerName).Info(
			jobCtx,
			"No job to run",
			logging.String(logging.EventTypeKey, logging.EventTypeStart),
			logging.Time(logging.EventAtKey, time.Now()),
			logging.String(logging.EventTzKey, osCfg.TimeZone()),
			logging.String(logging.JobNameKey, name),
			logging.Strings(logging.JobArgsKey, args),
		)
		return
	}

	defer close(done)

	done <- runner.Run(jobCtx, name, args)
}
