package worker

import (
	"context"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/retry"
)

const processLoggerName = "worker.process"

// handleResult は、Handle の結果を分類して Ack / Nack / FailureHandler に振り分けます。
// 併せて engine 所有 metric の更新（D2）と構造化ログ（D3）を行います。
func (r *run) handleResult(ctx context.Context, d delivery, err error) {
	m := d.msg
	if err == nil {
		acked := r.ack(ctx, d) // A1: 成功時のみ Ack
		r.cb.onSuccess(d.probe)
		if !acked {
			return
		}
		r.e.met.Processed(ctx)
		r.e.log.Named(processLoggerName).Debug(ctx, "message processed", msgFields(r.name, m)...)
		return
	}

	r.e.met.Failed(ctx)
	fields := append(msgFields(r.name, m), logging.Error(logging.ErrorKey, err))

	switch classify(err) {
	case catRetryable:
		nacked := r.nack(ctx, d) // A2
		r.cb.onFailure(d.probe)
		if !nacked {
			return
		}
		r.e.met.Retried(ctx)
		r.e.log.Named(processLoggerName).Warn(ctx, "retryable failure, nacked", fields...)
	case catPermanent:
		if r.failure == nil {
			r.cb.onSuccess(d.probe)
			r.e.log.Named(processLoggerName).Warn(ctx, "permanent failure, deferred to broker redrive", fields...)
			return
		}
		if !r.canSettle(ctx) {
			r.warnUnsettled(ctx, m, "drain deadline passed, dead-letter routing skipped")
			return
		}
		if ferr := r.routePermanent(ctx, d, err); ferr != nil { // A5
			// dead-letter 退避に失敗した。実際には退避できていないため DLQ 計上・成功ログは出さず、
			// Ack もしない（暗黙の再配送へ委ねる）。退避先障害は下流失敗として circuit へ計上する。
			r.cb.onFailure(d.probe)
			r.e.log.Named(processLoggerName).Error(ctx, "permanent failure, dead-letter routing failed", fields...)
			return
		}
		r.cb.onSuccess(d.probe)
	case catFatal:
		// A5（Fatal）: 何も伝えない。engine の停止は process が始めている。
		r.e.log.Named(processLoggerName).Error(ctx, "fatal failure, stopping engine", fields...)
	}
}

// routePermanent は、Permanent を FailureHandler へ退避して計上し、Ack します。
// 退避に失敗した場合は Ack せず、その error を返します（呼び出し元が circuit / ログを分岐する）。
func (r *run) routePermanent(ctx context.Context, d delivery, cause error) error {
	if err := r.safeFail(ctx, d.msg, cause); err != nil {
		r.logErr(ctx, "worker.failure", "failure handler error", err)
		return err
	}
	// Ack の前の延長の停止は drain の期限を越えて待ち得るため、退避できたことを先に残す。
	r.e.met.DLQ(ctx)
	r.e.log.Named(processLoggerName).Warn(
		ctx,
		"permanent failure, routed to dead-letter",
		append(msgFields(r.name, d.msg), logging.Error(logging.ErrorKey, cause))...,
	)
	r.ack(ctx, d)
	return nil
}

// safeFail は、per-message recover（A6）付きで FailureHandler へ退避します。panic は退避の失敗として返します。
func (r *run) safeFail(ctx context.Context, m worker.Message, cause error) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = r.recovered(ctx, m, rec, "panic recovered in failure handler")
		}
	}()

	return r.failure.Fail(ctx, m, cause)
}

// ack は、可視性の延長を止めてから Ack を試み、試みたかを返します。drain の期限を過ぎていれば試みません。
func (r *run) ack(ctx context.Context, d delivery) bool {
	d.stopExtend()
	if !r.canSettle(ctx) {
		r.warnUnsettled(ctx, d.msg, "drain deadline passed, ack skipped")
		return false
	}
	if err := r.consumer.Ack(ctx, d.msg); err != nil {
		r.logErr(ctx, "worker.ack", "ack error", err)
	}
	return true
}

// nack は、可視性の延長を止めてから、nackBackoff の遅延つきで再配送を試み、試みたかを返します。
// drain の期限を過ぎていれば試みません。
func (r *run) nack(ctx context.Context, d delivery) bool {
	d.stopExtend()
	delay := r.nackBackoff(d.msg.ReceiveCount)
	if !r.canSettle(ctx) {
		r.warnUnsettled(ctx, d.msg, "drain deadline passed, nack skipped")
		return false
	}
	if err := r.consumer.NackWithBackoff(ctx, d.msg, delay); err != nil {
		r.logErr(ctx, "worker.nack", "nack error", err)
	}
	return true
}

// nackBackoff は、ReceiveCount（1 起算）に対する再配送遅延を返します。
// 指数 backoff を full jitter で散らし、同時失敗の thundering herd を避けます。
func (r *run) nackBackoff(receiveCount int) time.Duration {
	// ReceiveCount は 1 起算、backoff.Duration は 0 起算。
	attempt := max(0, receiveCount-1)
	return retry.Full(r.e.set.nackBackoff().Duration(attempt))
}
