// Package worker は、worker 関連の依存性注入を提供します。
package worker

import (
	"fmt"
	"time"

	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	workerengine "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	workerboundary "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/xerrors"
)

// ErrInvalidShutdownGrace は、drain の上限が正でないか、停止猶予より短くない不整合を表します。
var ErrInvalidShutdownGrace = xerrors.New("invalid shutdown grace")

// EngineIn は、Engine の入力パラメータを表します。
type EngineIn struct {
	fx.In

	Workers []workerboundary.Worker `group:"workers"`
	Config  *config.WorkerConfig
	TF      observability.TracerFactory
	Metrics *otelmetrics.WorkerMetrics
	Logger  logging.Logger
}

// ValidateShutdownGrace は、0 < WORKER_DRAIN_TIMEOUT < APP_SHUTDOWN_TIMEOUT でなければ
// [ErrInvalidShutdownGrace] を返します。
//
// drain が停止猶予以上だと OnStop の drain が途中で打ち切られ、未完了の in-flight handler と後続の
// 停止処理（DB pool close 等）が競合し得ます。
func ValidateShutdownGrace(appCfg *config.ApplicationConfig, workerCfg *config.WorkerConfig) error {
	return validateShutdownGrace(workerCfg.DrainTimeout(), appCfg.ShutdownTimeout())
}

func validateShutdownGrace(drain, grace time.Duration) error {
	if drain <= 0 {
		return xerrors.Wrap(ErrInvalidShutdownGrace, fmt.Sprintf("WORKER_DRAIN_TIMEOUT (%s) must be positive", drain))
	}
	if drain >= grace {
		return xerrors.Wrap(ErrInvalidShutdownGrace, fmt.Sprintf(
			"WORKER_DRAIN_TIMEOUT (%s) must be shorter than APP_SHUTDOWN_TIMEOUT (%s)", drain, grace,
		))
	}
	return nil
}

// ProvideEngine は、WorkerConfig の設定から Engine を生成します。
func ProvideEngine(in EngineIn) (*workerengine.Engine, error) {
	c := in.Config
	set := workerengine.Settings{
		Concurrency:               c.Concurrency(),
		MaxInFlight:               c.MaxInFlight(),
		BatchSize:                 c.BatchSize(),
		ExtendInterval:            c.ExtendInterval(),
		DrainTimeout:              c.DrainTimeout(),
		ReceiveCountWarnThreshold: c.ReceiveCountWarnThreshold(),
		CircuitFailureThreshold:   c.CircuitFailureThreshold(),
		CircuitOpenBackoffInitial: c.CircuitOpenBackoffInitial(),
		CircuitOpenBackoffMax:     c.CircuitOpenBackoffMax(),
		CircuitHalfOpenProbe:      c.CircuitHalfOpenProbe(),
		ProgressStaleAfter:        c.ProgressStaleAfter(),
		NackBackoffInitial:        c.NackBackoffInitial(),
		NackBackoffMax:            c.NackBackoffMax(),
	}
	return workerengine.New(in.Workers, set, in.TF, in.Metrics, in.Logger)
}
