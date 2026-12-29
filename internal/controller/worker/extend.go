package worker

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/worker"
)

// ExtendVisibilityFactor は、Extend で延長する可視性を ExtendInterval の何倍にするかの係数です。
// 次の Extend まで可視性を保つため、周期より長い可視性を要求する 1 より大きい値にします。
const ExtendVisibilityFactor = 2

// startHeartbeat は、ExtendInterval ごとに可視性を延長するハートビート（A3）を開始し、停止関数を返します。
// ハートビートは、ctx の完了か drain の期限でも終わります。停止関数は、通信中の Extend が戻り、
// ハートビートの goroutine が終わるまで待ちます。
func (r *run) startHeartbeat(ctx context.Context, m worker.Message) func() {
	interval := r.e.set.ExtendInterval
	if interval <= 0 {
		return func() {
			// 延長しない設定なので、止めるハートビートが無い。
		}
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
