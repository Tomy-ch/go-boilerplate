package worker

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/worker"
)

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

// onPollError は、Receive の失敗をサーキットへ反映します（broker 到達不能など）。
func (r *run) onPollError(ctx context.Context, err error) {
	r.e.met.PollError(ctx)
	r.logErr(ctx, "worker.poll", "receive error", err)
	r.cb.onPollFailure()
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
