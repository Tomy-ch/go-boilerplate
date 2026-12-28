package worker

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"
)

// ExtendVisibilityFactor は、Extend で延長する可視性を ExtendInterval の何倍にするかの係数です。
// 次の Extend まで可視性を保つため、周期より長い可視性を要求する 1 より大きい値にします。
const ExtendVisibilityFactor = 2

// run は、Engine.Run 1 回ぶんの実行状態です。
type run struct {
	e        *Engine
	name     string
	consumer worker.Consumer
	handler  worker.Handler
	failure  worker.FailureHandler

	cb        *circuit
	inflight  chan struct{} // in-flight 上限セマフォ（B2）
	conc      chan struct{} // 同時 Handle 上限セマフォ（B1）
	slotFreed chan struct{} // in-flight 解放の通知（poll loop 起床用）
	keyed     *keyedDispatcher
	wg        sync.WaitGroup

	stopping      <-chan struct{} // 停止の合図か Fatal で閉じる（以後、新しい Handle を始めない）
	intakeClosed  chan struct{}   // poll loop が戻ると閉じる
	drainMu       sync.Mutex
	drainDeadline time.Time // 確定の通信を始めてよい期限（poll loop が戻るまでゼロ値）

	cancel  context.CancelFunc
	fatalMu sync.Mutex
	fatal   error
}

func newRun(e *Engine, w worker.Worker) *run {
	set := e.set
	r := &run{
		e:         e,
		name:      w.Name(),
		consumer:  w.Consumer(),
		handler:   w.Handler(),
		failure:   w.FailureHandler(),
		cb:        newCircuit(set.CircuitFailureThreshold, set.circuitBackoff()),
		inflight:  make(chan struct{}, set.MaxInFlight),
		conc:      make(chan struct{}, set.Concurrency),
		slotFreed: make(chan struct{}, 1),

		intakeClosed: make(chan struct{}),
	}
	r.keyed = newKeyedDispatcher(set.MaxInFlight, r.process)
	return r
}

// loop は、parent の完了 or Fatal まで受信を続け、drain してから、記録された Fatal を返します。
// 処理と確定には、parent の値だけを引き継ぎ、drain が終わるまで有効な context を渡します。
func (r *run) loop(parent context.Context) error {
	intake, cancel := context.WithCancel(parent)
	defer cancel()
	r.cancel = cancel
	r.stopping = intake.Done()
	work, stopWork := context.WithCancel(context.WithoutCancel(parent))
	defer stopWork()

	r.poll(intake, work)
	cancel()
	deadline := r.startDrain()
	close(r.intakeClosed)
	r.drain(deadline)
	stopWork()
	return r.fatalErr()
}

// poll は、ctx 完了まで受信と dispatch を繰り返します。work は、受信したメッセージの処理に渡す context です。
func (r *run) poll(ctx, work context.Context) {
	receiveFailures := 0
	for {
		r.e.markProgress()
		n, probe, ok := r.acquire(ctx)
		if !ok {
			return
		}
		msgs, err := r.consumer.Receive(ctx, n)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.onPollError(ctx, err)
			if !r.waitReceiveBackoff(ctx, receiveFailures) {
				return
			}
			receiveFailures++
			continue
		}
		receiveFailures = 0
		r.cb.probeReceived(probe, len(msgs))
		r.dispatchAll(work, msgs, probe)
	}
}

// acquire は、Receive を許可できる状態になるまで待ち、取得件数と、その受信が属する試行（通常の受信なら nil）を返します。
// サーキットが Open なら cooldown を待ち、in-flight に空きが出るまで待つ二段ゲートです。
// スロット待ちの間に Open へ遷移しうるため、待機後に状態を再確認します。
func (r *run) acquire(ctx context.Context) (int, *probeBatch, bool) {
	for {
		if ctx.Err() != nil {
			return 0, nil, false
		}
		if r.cb.phaseNow() == phaseOpen {
			if !r.waitCooldown(ctx) {
				return 0, nil, false
			}
			continue
		}
		free, ok := r.waitForSlot(ctx)
		if !ok {
			return 0, nil, false
		}
		// phase は 1 度だけ snapshot して判定する（複数回 phaseNow() すると
		// その間の trip() 割り込みで Open なのに BatchSize 件 Receive しうる TOCTOU を防ぐ）。
		switch r.cb.phaseNow() {
		case phaseOpen:
			continue
		case phaseHalfOpen:
			if probe := r.cb.beginProbe(); probe != nil {
				return min(r.e.set.CircuitHalfOpenProbe, free), probe, true
			}
			// 試行の結果待ち。結果が確定して Closed/Open へ遷移するまで新規 Receive を
			// 止め、in-flight 解放（試行の結果の到来で slotFreed が鳴る）で起床して再評価する。
			select {
			case <-ctx.Done():
				return 0, nil, false
			case <-r.slotFreed:
				r.e.markProgress() // 試行の結果待ちからの起床は進捗とみなし、待つ間の readiness stale を避ける
			}
			continue
		default:
			return min(r.e.set.BatchSize, free), nil, true
		}
	}
}

// waitForSlot は、in-flight に空きが出るまで待ち、空き数を返します（B2 のゲート）。
func (r *run) waitForSlot(ctx context.Context) (int, bool) {
	for {
		free := cap(r.inflight) - len(r.inflight)
		if free > 0 {
			return free, true
		}
		select {
		case <-ctx.Done():
			return 0, false
		case <-r.slotFreed:
		}
	}
}

// waitCooldown は、Open の cooldown を待って Half-open へ遷移します。
func (r *run) waitCooldown(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(r.cb.cooldown()):
		r.cb.toHalfOpen()
		return true
	}
}

// waitReceiveBackoff は、受信エラーの後、次の受信まで待ちます。attempt は連続する受信エラーの回数（0 起算）です。
// サーキットが Open なら cooldown が待機を担うため、待たずに true を返します。
func (r *run) waitReceiveBackoff(ctx context.Context, attempt int) bool {
	if r.cb.phaseNow() == phaseOpen {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(r.e.set.receiveBackoff().Duration(attempt)):
		return true
	}
}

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

// startDrain は、drain の期限を現在時刻から決めて返します。
func (r *run) startDrain() time.Time {
	// 期限を決めてから見えるようになるまでの間に、canSettle が期限なしと判定しないよう、まとめて行う。
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	r.drainDeadline = time.Now().Add(r.e.set.DrainTimeout)
	return r.drainDeadline
}

// canSettle は、Ack / Nack / Fail / Extend を新しく始めてよいかを返します。drain の期限ちょうどからは false です。
func (r *run) canSettle(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	// ctx のキャンセルは期限より遅れて届き得るため、時刻も見る。
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	return r.drainDeadline.IsZero() || time.Now().Before(r.drainDeadline)
}

// warnUnsettled は、drain の期限を過ぎたために確定の通信を始めなかったことを記録します。
func (r *run) warnUnsettled(ctx context.Context, m worker.Message, msg string) {
	r.e.log.Named("worker.drain").Warn(ctx, msg, msgFields(r.name, m)...)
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
			r.e.log.Named("worker.recover").Error(
				ctx,
				"panic recovered in handler",
				append(
					msgFields(r.name, m),
					logging.String(logging.PanicKey, observability.PanicText(rec)),
					logging.Strings(logging.InternalStackTraceKey, logging.SplitStackLines(string(debug.Stack()))),
				)...,
			)
			err = xerrors.Wrap(apperror.ErrRetryable, "panic recovered in handler")
		}
	}()

	return r.handler.Handle(ctx, m)
}

// startHeartbeat は、ExtendInterval ごとに可視性を延長するハートビート（A3）を開始し、停止関数を返します。
// ハートビートは、ctx の完了か drain の期限でも終わります。停止関数は、通信中の Extend が戻り、
// ハートビートの goroutine が終わるまで待ちます。
func (r *run) startHeartbeat(ctx context.Context, m worker.Message) func() {
	interval := r.e.set.ExtendInterval
	if interval <= 0 {
		return func() {}
	}

	ctx = r.withTrace(ctx, m)
	done := make(chan struct{})
	stopped := make(chan struct{})
	ticker := time.NewTicker(interval) // goroutine が動き出すまでの遅れで、最初の延長を遅らせない
	go func() {
		defer close(stopped)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !r.extend(ctx, m, done) {
					return
				}
			}
		}
	}()

	return sync.OnceFunc(func() {
		close(done)
		<-stopped
	})
}

// extend は、可視性を ExtendInterval の ExtendVisibilityFactor 倍へ延長し、延長を続けてよければ true を返します。
// done が閉じているか、drain の期限を過ぎていれば、延長せずに false を返します。
func (r *run) extend(ctx context.Context, m worker.Message, done <-chan struct{}) bool {
	select {
	case <-done: // 周期と停止が同時に来ると、呼び出し元の select は周期を選び得る
		return false
	default:
	}
	if !r.canSettle(ctx) {
		return false
	}
	err := r.consumer.Extend(ctx, m, r.e.set.ExtendInterval*ExtendVisibilityFactor)
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		return false // 打ち切られた Extend の失敗は握り潰してよい（確定していないので再配送され得る）
	}
	// 握り潰さず可視化する。lease 延長失敗は早期再配送→重複処理の予兆。
	r.e.met.ExtendError(ctx)
	r.e.log.Named("worker.extend").Warn(
		ctx,
		"extend failed",
		append(msgFields(r.name, m), logging.Error(logging.ErrorKey, err))...,
	)
	return true
}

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
		r.e.log.Named("worker.process").Debug(ctx, "message processed", msgFields(r.name, m)...)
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
		r.e.log.Named("worker.process").Warn(ctx, "retryable failure, nacked", fields...)
	case catPermanent:
		if r.failure == nil {
			r.cb.onSuccess(d.probe)
			r.e.log.Named("worker.process").Warn(ctx, "permanent failure, deferred to broker redrive", fields...)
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
			r.e.log.Named("worker.process").Error(ctx, "permanent failure, dead-letter routing failed", fields...)
			return
		}
		r.cb.onSuccess(d.probe)
	case catFatal:
		// A5（Fatal）: 何も伝えない。engine の停止は process が始めている。
		r.e.log.Named("worker.process").Error(ctx, "fatal failure, stopping engine", fields...)
	}
}

// routePermanent は、Permanent を FailureHandler へ退避して計上し、Ack します。
// 退避に失敗した場合は Ack せず、その error を返します（呼び出し元が circuit / ログを分岐する）。
func (r *run) routePermanent(ctx context.Context, d delivery, cause error) error {
	if err := r.failure.Fail(ctx, d.msg, cause); err != nil {
		r.logErr(ctx, "worker.failure", "failure handler error", err)
		return err
	}
	// Ack の前の延長の停止は drain の期限を越えて待ち得るため、退避できたことを先に残す。
	r.e.met.DLQ(ctx)
	r.e.log.Named("worker.process").Warn(
		ctx,
		"permanent failure, routed to dead-letter",
		append(msgFields(r.name, d.msg), logging.Error(logging.ErrorKey, cause))...,
	)
	r.ack(ctx, d)
	return nil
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

// onPollError は、Receive の失敗をサーキットへ反映します（broker 到達不能など）。
func (r *run) onPollError(ctx context.Context, err error) {
	r.e.met.PollError(ctx)
	r.logErr(ctx, "worker.poll", "receive error", err)
	r.cb.onPollFailure()
}

// warnIfPoison は、再配送回数が閾値以上のとき warn します（A7。打ち切りは docs/design/worker.md §4 の DLQ）。
func (r *run) warnIfPoison(ctx context.Context, m worker.Message) {
	th := r.e.set.ReceiveCountWarnThreshold
	if th <= 0 || m.ReceiveCount < th {
		return
	}
	r.e.log.Named("worker.poison").Warn(ctx, "receive count threshold reached", msgFields(r.name, m)...)
}

// triggerFatal は、Fatal を記録して受信を止めます。ほかの処理は drain の期限まで続きます。
func (r *run) triggerFatal(err error) {
	r.fatalMu.Lock()
	if r.fatal == nil {
		r.fatal = err
	}
	r.fatalMu.Unlock()
	r.cancel()
}

func (r *run) fatalErr() error {
	r.fatalMu.Lock()
	defer r.fatalMu.Unlock()
	return r.fatal
}

func (r *run) logErr(ctx context.Context, name, msg string, err error) {
	r.e.log.Named(name).Error(ctx, msg, logging.Error(logging.ErrorKey, err))
}

// drain は、in-flight の完了を deadline まで待ちます（C1。確定していないものは再配送され得る）。
func (r *run) drain(deadline time.Time) {
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Until(deadline)):
	}
}
