// Package idempotencygc は、TTL 失効した冪等性キーを削除する GC ジョブを提供します。
// 外部スケジューラ（k8s CronJob / cron）が `cmd job idempotency-gc` をワンショット起動する想定です。
package idempotencygc

import (
	"context"

	controllerjob "go-boilerplate/internal/controller/job"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/job"
	"go-boilerplate/internal/usecase/idempotency"
)

const jobName = "idempotency-gc"

const (
	// resultMessage は、完走時の結果ログのメッセージです。
	resultMessage = "Result: expired idempotency keys deleted"
	// abortedMessage は、中断時の結果ログのメッセージです。
	abortedMessage = "Result: idempotency GC aborted, the reported keys are already deleted"
)

type jobImpl struct {
	logging logging.Logger
	tracer  observability.LayerTracer
	gc      idempotency.GCUsecase
}

// New は、冪等性キー GC ジョブを初期化します。
func New(
	logging logging.Logger,
	tf observability.TracerFactory,
	gc idempotency.GCUsecase,
) job.Job {
	return &jobImpl{
		logging: logging,
		tracer:  tf.Controller(),
		gc:      gc,
	}
}

// Name は、このジョブの名前を返します。
func (j *jobImpl) Name() string {
	return jobName
}

// Execute は、失効した冪等性キーをバッチ削除します。--batch-size=N で 1 バッチの件数を指定できます。
// 途中で失敗した場合も、確定した削除件数を出力してからエラーを返します。
func (j *jobImpl) Execute(ctx context.Context, args []string) error {
	ctx, endSpan := j.tracer.Start(ctx)
	defer endSpan()

	batchSize, err := controllerjob.ParseBatchSize(args)
	if err != nil {
		return err
	}

	deleted, err := j.gc.SweepExpired(ctx, batchSize)
	if err != nil {
		j.logging.Named(jobName).Warn(ctx, abortedMessage, logging.Int64(logging.JobResultKey, deleted))
		return err
	}

	j.logging.Named(jobName).Info(ctx, resultMessage, logging.Int64(logging.JobResultKey, deleted))
	return nil
}
