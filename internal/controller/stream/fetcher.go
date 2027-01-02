package stream

import (
	"context"
	"time"

	"golang.org/x/sync/semaphore"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"
)

// 読み進めを起こした契機。realtime.replay.* の trigger label に載る安定値です。
const (
	// triggerInitial は、接続を確定した直後の初回 replay です。
	triggerInitial = "initial"
	// triggerWakeup は、fan-out で届いた通知です。
	triggerWakeup = "wakeup"
	// triggerCatchUp は、通知の欠落を埋める周期の読み直しです。
	triggerCatchUp = "catchup"
)

// fetcher は、1 接続ぶんの読み直しを回します。読んだ位置はこの goroutine だけが持つので、
// 位置の同期は要りません。
type fetcher struct {
	conn     *connection
	replayer ucrealtime.Replayer
	sem      *semaphore.Weighted
	sleeper  clock.Sleeper
	log      logging.Logger
	metrics  *otelmetrics.RealtimeMetrics
	// fetched は、buffer へ入れ終えた位置です。次の読み取りはこの後ろから始めます。
	fetched rt.Sequence
	// catchingUp は、読み始めたがまだ追いついていない通知の一群です。
	catchingUp wakeupBatch
	// holdsSlot は、初回 replay のために Stream が確保した枠をまだ持っているかどうかです。
	holdsSlot bool
}

// jitteredCatchUp は、次の周期 catch-up までの待ち時間を返します。全接続が同じ時刻に
// EventLog を読みに行かないよう、固定周期に full jitter を上乗せします。
func jitteredCatchUp() time.Duration {
	return catchUpInterval + retry.Full(catchUpJitter)
}

// contiguousPrefix は、after の次から位置が 1 ずつ続く先頭の件数を返します。
func contiguousPrefix(after rt.Sequence, events []rt.DeliveryEvent) int {
	for i, e := range events {
		if e.Sequence != after+rt.Sequence(i)+1 {
			return i
		}
	}

	return len(events)
}

// run は、初回 replay を Stream が確保した枠のまま走らせ、以降は wakeup と周期 catch-up で読み直します。
func (f *fetcher) run(ctx context.Context) {
	defer f.releaseSlot()

	f.drainPages(ctx, triggerInitial)
	f.releaseSlot()

	catchUp := startTicker(ctx, f.sleeper, jitteredCatchUp)
	for {
		trigger, ok := f.awaitTrigger(ctx, catchUp)
		if !ok {
			return
		}

		if err := f.sem.Acquire(ctx, 1); err != nil {
			return
		}

		f.catchingUp = f.catchingUp.merge(f.conn.backlog.take())
		f.drainPages(ctx, trigger)
		f.sem.Release(1)
	}
}

// awaitTrigger は、次に読み直す契機を待ち、その契機を返します。接続が終わるなら false を返します。
// wakeup は既に追いついていれば読み直さず、周期 catch-up は通知の欠落を埋めるため常に読みます。
func (f *fetcher) awaitTrigger(ctx context.Context, catchUp <-chan struct{}) (string, bool) {
	for {
		select {
		case <-ctx.Done():
			return "", false
		case <-f.conn.quit:
			return "", false
		case <-catchUp:
			return triggerCatchUp, true
		case <-f.conn.signal:
			if f.conn.backlog.waiting() {
				return triggerWakeup, true
			}
		}
	}
}

// drainPages は、追いつくまで EventLog を読み進めます。semaphore の枠を持った状態で呼びます。
// trigger は、この読み進めを起こした契機です。
func (f *fetcher) drainPages(ctx context.Context, trigger string) {
	f.metrics.ReplayStarted(ctx)

	var replayed int64
	defer func() {
		f.metrics.ReplayFinished(ctx)
		f.metrics.ReplayExecuted(ctx, trigger, replayed)
	}()

	for {
		events, hasMore, err := f.replayer.ReadPage(ctx, f.conn.stream, f.fetched)
		if err != nil {
			if f.interrupted(ctx, err) {
				return
			}

			// 依存の不調でこの接続は閉じず、次の読み直しに委ねます（docs/design/realtime-delivery.md §2.6）。
			f.log.Warn(ctx, "failed to read the event log for a stream connection",
				logging.String(logging.StreamIDKey, string(f.conn.stream)),
				logging.Error(logging.ErrorKey, err))
			f.metrics.ReplayFailed(ctx)

			return
		}

		if len(events) == 0 {
			return
		}

		n := contiguousPrefix(f.fetched, events)
		pushed := f.push(events[:n])
		replayed += int64(pushed)
		f.settle(ctx)

		if pushed < n {
			return
		}

		if n < len(events) {
			f.conn.closeWith(resyncControl(), closeReasonResync)

			return
		}

		if !hasMore {
			return
		}
	}
}

// settle は、読み終えた位置を backlog へ伝え、追いついた一群があれば遅れを記録します。
func (f *fetcher) settle(ctx context.Context) {
	f.conn.backlog.advance(f.fetched)

	if f.catchingUp.empty() || f.fetched < f.catchingUp.upTo {
		return
	}

	f.metrics.CatchUpLag(ctx, float64(time.Since(f.catchingUp.since).Milliseconds()))
	f.catchingUp = wakeupBatch{}
}

// interrupted は、読み取りの失敗が、接続が終わって取り消されたことによるものかどうかを返します。
func (f *fetcher) interrupted(ctx context.Context, err error) bool {
	if !xerrors.Is(err, apperror.ErrCanceled) {
		return false
	}

	select {
	case <-f.conn.quit:
		return true
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// push は、読んだ event を送出 buffer へ入れ、入れられた件数を返します。
// 満杯なら event を捨てずに RETRY_LATER を試みて接続を閉じます（README「Runtime」）。既に閉じていれば入れません。
func (f *fetcher) push(events []rt.DeliveryEvent) int {
	for i, e := range events {
		// 次の select に混ぜると、既に閉じた接続でも、空いた buffer へ入れることがあります。
		select {
		case <-f.conn.quit:
			return i
		default:
		}

		select {
		case f.conn.events <- e:
			f.fetched = e.Sequence
		default:
			f.conn.closeWith(retryLaterControl(), closeReasonSlowClient)

			return i
		}
	}

	return len(events)
}

// releaseSlot は、初回 replay の枠を返します。2 度目以降は何もしません。
func (f *fetcher) releaseSlot() {
	if !f.holdsSlot {
		return
	}

	f.holdsSlot = false
	f.sem.Release(1)
}
