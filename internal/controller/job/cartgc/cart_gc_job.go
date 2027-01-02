// Package cartgc は、有効期限を過ぎたカートを削除する GC ジョブを提供します。
// 外部スケジューラ（k8s CronJob / cron）が `cmd job cart-gc` をワンショット起動する想定です。
package cartgc

import (
	"context"

	controllerjob "go-boilerplate/internal/controller/job"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/job"
	"go-boilerplate/internal/usecase/cart"
)

const jobName = "cart-gc"

const (
	// resultMessage は、完走時の結果ログのメッセージです。
	resultMessage = "Result: expired carts deleted"

	// abortedMessage は、中断時の結果ログのメッセージです。
	abortedMessage = "Result: cart GC aborted, the reported carts are already deleted"
)

type jobImpl struct {
	logging logging.Logger
	tracer  observability.LayerTracer
	usecase cart.Usecase
}

// New は、カート GC ジョブを初期化します。
func New(
	logging logging.Logger,
	tf observability.TracerFactory,
	usecase cart.Usecase,
) job.Job {
	return &jobImpl{
		logging: logging,
		tracer:  tf.Controller(),
		usecase: usecase,
	}
}

// Name は、このジョブの名前を返します。
func (j *jobImpl) Name() string {
	return jobName
}

// Execute は、有効期限を過ぎたカートをバッチ削除します。--batch-size=N で 1 バッチの件数を指定できます。
// 途中で失敗した場合も、確定した削除件数を出力してからエラーを返します。
func (j *jobImpl) Execute(ctx context.Context, args []string) error {
	ctx, endSpan := j.tracer.Start(ctx)
	defer endSpan()

	batchSize, err := controllerjob.ParseBatchSize(args)
	if err != nil {
		return err
	}

	deleted, err := j.usecase.PurgeExpired(ctx, batchSize)
	if err != nil {
		j.logging.Named(jobName).Warn(ctx, abortedMessage, logging.Int64(logging.JobResultKey, int64(deleted)))
		return err
	}

	j.logging.Named(jobName).Info(ctx, resultMessage, logging.Int64(logging.JobResultKey, int64(deleted)))
	return nil
}
