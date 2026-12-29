package worker

import (
	"context"
	"runtime/debug"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/xerrors"
)

// dispatchAll は、受信メッセージを in-flight 計上し、可視性の延長を始めてから dispatch へ回します。
func (r *run) dispatchAll(ctx context.Context, msgs []worker.Message, probe *probeBatch) {
	if len(msgs) == 0 {
		return
	}
	r.e.met.Received(ctx, int64(len(msgs)))
	for _, m := range msgs {
		r.inflight <- struct{}{}
		r.e.met.InFlightAdd(ctx, 1)
		r.wg.Add(1)
		r.keyed.dispatch(ctx, delivery{msg: m, probe: probe, stopExtend: r.startHeartbeat(ctx, m)})
	}
}

// process は、1 メッセージの処理単位です（B1 の同時数制御・span・分類処理）。
func (r *run) process(ctx context.Context, d delivery) {
	defer r.finishMessage(ctx)
	defer d.stopExtend() // Ack も Nack も呼ばない経路でも、延長を残さない

	m := d.msg
	ctx = r.withTrace(ctx, m) // D1: traceparent から trace 継続
	ctx, endSpan := r.e.tracer.Start(ctx)
	defer endSpan()

	if !r.beginHandle(ctx, m) {
		r.returnUnstarted(ctx, d)
		return
	}
	defer func() { <-r.conc }()

	start := time.Now()
	err := r.safeHandle(ctx, m)
	r.e.met.RecordLatencyMs(ctx, msSince(start))
	if err != nil && classify(err) == catFatal {
		r.triggerFatal(err) // 通信中の Extend が戻らなくても停止を始められるよう、heartbeat を待つ前に記録する
	}
	r.handleResult(ctx, d, err)
}

// beginHandle は、同時実行の枠を取り、Handle を始めてよければ true を返します。
// engine が停止中なら、枠を持たずに false を返します。
func (r *run) beginHandle(ctx context.Context, m worker.Message) bool {
	select {
	case r.conc <- struct{}{}:
	case <-r.stopping:
		return false
	}
	r.warnIfPoison(ctx, m)
	select {
	case <-r.stopping: // 枠と停止が同時に来ると、上の select は枠を選び得る
		<-r.conc
		return false
	default:
		return true
	}
}

// returnUnstarted は、Handle を始めなかったメッセージを、遅延なしで再配送へ戻します。
// 同じ Run が受け直さないよう、poll loop が戻るのを待ってから戻します。
func (r *run) returnUnstarted(ctx context.Context, d delivery) {
	<-r.intakeClosed
	d.stopExtend()
	if !r.canSettle(ctx) {
		r.warnUnsettled(ctx, d.msg, "drain deadline passed, nack skipped")
		return
	}
	if err := r.consumer.Nack(ctx, d.msg); err != nil {
		r.logErr(ctx, "worker.nack", "nack error", err)
	}
}

// finishMessage は、in-flight トークンを解放し poll loop を起床させます。
func (r *run) finishMessage(ctx context.Context) {
	<-r.inflight
	r.e.met.InFlightAdd(ctx, -1)
	select {
	case r.slotFreed <- struct{}{}:
	default:
	}
	r.wg.Done()
}

// msSince は、start からの経過時間をミリ秒（小数）で返します。
func msSince(start time.Time) float64 {
	return float64(time.Since(start)) / float64(time.Millisecond)
}

// safeHandle は、per-message recover（A6）付きで Handle を実行します。
func (r *run) safeHandle(ctx context.Context, m worker.Message) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = r.recovered(ctx, m, rec, "panic recovered in handler")
		}
	}()

	return r.handler.Handle(ctx, m)
}

// recovered は、recover で受け取った rec をログへ残し、代わりに返す retryable な error を作ります。
// ログの呼び出し元は、この関数を呼んだ所になります。
func (r *run) recovered(ctx context.Context, m worker.Message, rec any, msg string) error {
	r.e.log.Named("worker.recover").CallerSkip(1).Error(
		ctx,
		msg,
		append(
			msgFields(r.name, m),
			logging.String(logging.PanicKey, observability.PanicText(rec)),
			logging.Strings(logging.InternalStackTraceKey, logging.SplitStackLines(string(debug.Stack()))),
		)...,
	)
	return xerrors.Wrap(apperror.ErrRetryable, msg)
}

// warnIfPoison は、再配送回数が閾値以上のとき warn します（A7。打ち切りは docs/design/worker.md §4 の DLQ）。
func (r *run) warnIfPoison(ctx context.Context, m worker.Message) {
	th := r.e.set.ReceiveCountWarnThreshold
	if th <= 0 || m.ReceiveCount < th {
		return
	}
	r.e.log.Named("worker.poison").Warn(ctx, "receive count threshold reached", msgFields(r.name, m)...)
}
