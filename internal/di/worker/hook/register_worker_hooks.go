// Package hook は、worker のライフサイクルフックを提供します。
package hook

import (
	"context"

	cliworker "go-boilerplate/internal/cli/worker"
	"go-boilerplate/internal/config"
	workerengine "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/logging"
	workerboundary "go-boilerplate/internal/usecase/boundary/worker"
)

// StopGrace は、プロセスの停止の猶予のうち、worker の起動が使う部分です。
type StopGrace interface {
	// Fail は、起動の失敗を、片付けを始める前に受け取り、猶予がまだなら始めます。
	Fail(err error)
	// StopRequested は、猶予が始まっていれば、engine を起動せずに片付ける理由を返します。始まっていなければ nil です。
	StopRequested() error
}

// RegisterWorkerHooks は、worker engine と health listener のライフサイクルフックを登録します。
// health listener は OnStart で起動し OnStop で停止します。待ち受けられなければ engine を起動せず、OnStart が失敗します。
// 待ち受けた後に停止を求められていれば、待ち受けを閉じて engine を起動せず、その理由を返します。
// engine の起動・停止契約は [lifecycle.SupervisedRunner] に従います。
func RegisterWorkerHooks(
	reg lifecycle.Registrar,
	engine *workerengine.Engine,
	state workerboundary.State,
	wc *config.WorkerConfig,
	logger logging.Logger,
	grace StopGrace,
) {
	startHealth, stopHealth := cliworker.NewHealthServer(wc.HealthListenAddr(), engine.Healthy, logger)

	lifecycle.SupervisedRunner{
		OnStartAux: func(ctx context.Context) error {
			if err := startHealth(ctx); err != nil {
				grace.Fail(err)
				return err
			}
			if reason := grace.StopRequested(); reason != nil {
				stopHealth(ctx)
				return reason
			}
			return nil
		},
		Body: func(ctx context.Context) {
			name, done := state.Snapshot()
			if done == nil {
				logger.Named("worker.Hooks").Info(ctx, "No worker to run", logging.String(logging.WorkerNameKey, name))
				return
			}
			defer close(done)
			done <- engine.Run(ctx, name)
		},
		OnStopAux: stopHealth,
	}.Register(reg)
}
