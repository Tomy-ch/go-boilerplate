// Package outboxgc は、retention を超えた published 済みの outbox エントリを削除する GC ジョブを提供します。
// 外部スケジューラ（k8s CronJob / cron）が `cmd job outbox-gc` をワンショット起動する想定です。
package outboxgc

import (
	"context"

	controllerjob "go-boilerplate/internal/controller/job"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/job"
	"go-boilerplate/internal/usecase/outbox"
)

const jobName = "outbox-gc"

const (
	// resultMessage は、完走時の結果ログのメッセージです。
	resultMessage = "Result: published outbox rows deleted"
	// abortedMessage は、中断時の結果ログのメッセージです。
	abortedMessage = "Result: outbox GC aborted, the reported rows are already deleted"
)

type jobImpl struct {
	logging logging.Logger
	tracer  observability.LayerTracer
	gc      outbox.GCUsecase
}

// New は、outbox GC ジョブを初期化します。
func New(
	logging logging.Logger,
	tf observability.TracerFactory,
	gc outbox.GCUsecase,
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

// Execute は、retention を超えた published エントリをバッチ削除します。--batch-size=N で 1 バッチの件数を指定できます。
// 途中で失敗した場合も、確定した削除件数を出力してからエラーを返します。
func (j *jobImpl) Execute(ctx context.Context, args []string) error {
	ctx, endSpan := j.tracer.Start(ctx)
	defer endSpan()

	batchSize, err := controllerjob.ParseBatchSize(args)
	if err != nil {
		return err
	}

	deleted, err := j.gc.SweepPublished(ctx, batchSize)
	if err != nil {
		j.logging.Named(jobName).Warn(ctx, abortedMessage, logging.Int64(logging.JobResultKey, deleted))
		return err
	}

	j.logging.Named(jobName).Info(ctx, resultMessage, logging.Int64(logging.JobResultKey, deleted))
	return nil
}
