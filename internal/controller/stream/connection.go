package stream

import (
	"context"
	"net"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/stream/gen"
	"go-boilerplate/internal/logging"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"
)

// 接続が閉じた理由。構造化ログの値であり、realtime.connections.closed の reason label でもあります。
const (
	// closeReasonClientGone は、client 側が読むのをやめた（切断・EOF）ことを表します。
	closeReasonClientGone = "client_gone"
	// closeReasonSlowClient は、client が追いつけず送出 buffer が溢れたか、書き込みが期限切れしたことを表します。
	closeReasonSlowClient = "slow_client"
	// closeReasonLifetime は、connection maximum lifetime に到達したことを表します。
	closeReasonLifetime = "lifetime"
	// closeReasonRevoked は、subject の権利が取り下げられたことを表します。
	closeReasonRevoked = "revoked"
	// closeReasonDraining は、instance が停止に入ったことを表します。
	closeReasonDraining = "draining"
	// closeReasonResync は、cursor の続きが EventLog に無く、正本からの取り直しが要ることを表します。
	closeReasonResync = "resync"
	// closeReasonCanceled は、request context が終わった（client 切断か shutdown）ことを表します。
	closeReasonCanceled = "canceled"
	// closeReasonCommitFailed は、レスポンスを確定できずに終わったことを表します。
	closeReasonCommitFailed = "commit_failed"
	// closeReasonRevalidationFailed は、索引へ載せた直後の ticket 再検証が通らなかったことを表します。
	// closeReasonRevoked と分けるのは、こちらが「確定前に断った」であり、failure が
	// 失効とは限らない（store に届かない場合も含む）ためです。
	closeReasonRevalidationFailed = "revalidation_failed"
)

// 確定前に接続を断った理由。realtime.connections.rejected の reason label に載る安定値です。
// 停止中の拒否は closeReasonDraining と同じ語を使います（同じ事情の別の現れ方のため）。
const (
	// rejectReasonCapacity は、この instance の接続数が上限に達していたことを表します。
	rejectReasonCapacity = "capacity"
	// rejectReasonAdmission は、初回 replay の枠が空くのを待ち切れなかったことを表します。
	rejectReasonAdmission = "admission"
	// rejectReasonDegraded は、Realtime の依存が不調で新規接続を受けられないことを表します。
	rejectReasonDegraded = "degraded"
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

// connection は、索引に載ってから終わるまでの 1 本の SSE 接続です。
// 確定した後は、読む側（fetcher）と書く側（pump）の 2 つの goroutine が channel だけで繋がります（README「Runtime」）。
type connection struct {
	// id は、registry の索引に使う instance 内で一意な番号です。
	id uint64
	// subject は、ticket が束縛された subject です。失効通知はこれで接続を引きます。
	subject string
	// stream は、この接続が配信する stream です。wakeup はこれで接続を引きます。
	stream rt.StreamID
	// issuedAt は、ticket の発行時刻です。
	issuedAt time.Time
	// openedAt は、索引に載った時刻です。閉じるときに滞在時間へ変えます。
	openedAt time.Time

	// events は、読んだ event を送出まで待たせる buffer です。溢れたら接続を閉じます。
	events chan rt.DeliveryEvent
	// control は、client へ渡す最後の指示を 1 つだけ積みます。到達は保証されません（設計 §4.3）。
	control chan gen.ControlEvent
	// signal は、wakeup が届いたことを fetcher へ伝えます。
	signal chan struct{}
	// backlog は、wakeup が伝えてきた位置のうち、fetcher がまだ読み始めていない分です。
	backlog backlog

	// quit は、接続を閉じると決まったときに閉じられます。
	quit chan struct{}
	// done は、接続が索引から外れたときに閉じられます。drain はこれを待ちます。
	done chan struct{}

	quitOnce sync.Once
	// reason は、最初に接続を閉じた側が記録した理由です。close が戻るか quit が閉じた後にだけ読みます。
	reason string
}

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

func newConnection(id uint64, req StreamRequest) *connection {
	return &connection{
		id:       id,
		subject:  req.Subject,
		stream:   req.Destination,
		issuedAt: req.IssuedAt,
		openedAt: time.Now(),
		events:   make(chan rt.DeliveryEvent, connectionBuffer),
		control:  make(chan gen.ControlEvent, 1),
		signal:   make(chan struct{}, 1),
		backlog:  backlog{read: req.Cursor},
		quit:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// close は、接続を閉じると決めます。最初の呼び出しの reason だけが記録され、以降は無視されます。
func (c *connection) close(reason string) {
	c.quitOnce.Do(func() {
		c.reason = reason
		close(c.quit)
	})
}

// closeWith は、client へ渡す指示を積んでから接続を閉じます。理由の確定を指示の積載より前に置くので、
// pump が指示を先に拾って戻り、Stream の後片付けが先に close を呼んでも、記録される理由はこちらのままです。
func (c *connection) closeWith(ev gen.ControlEvent, reason string) {
	c.quitOnce.Do(func() {
		c.reason = reason
		c.signalControl(ev)
		close(c.quit)
	})
}

// closed は、接続を閉じると決まっているかを返します。
func (c *connection) closed() bool {
	select {
	case <-c.quit:
		return true
	default:
		return false
	}
}

// signalControl は、client へ渡す指示を 1 つ積みます。既に積まれていれば捨てます。
func (c *connection) signalControl(ev gen.ControlEvent) {
	select {
	case c.control <- ev:
	default:
	}
}

// takeControl は、積まれている指示があれば取り出します。
func (c *connection) takeControl() (gen.ControlEvent, bool) {
	select {
	case ev := <-c.control:
		return ev, true
	default:
		return gen.ControlEvent{}, false
	}
}

// wake は、stream の位置が upTo まで進んだことを、読み取りを待たずに伝えます。
// 重複と後戻りがあってもよく、どちらも待っている位置を下げません（ADR-0073）。
func (c *connection) wake(upTo rt.Sequence) {
	c.backlog.note(upTo)

	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// startTicker は、sleeper で interval() ごとに tick を送る goroutine を起こします。
// 受け手が遅れた分の tick は畳まれ、goroutine は詰まりません。ctx が終わると goroutine も終わります。
func startTicker(ctx context.Context, sleeper clock.Sleeper, interval func() time.Duration) <-chan struct{} {
	ch := make(chan struct{}, 1)

	go func() {
		for {
			if err := sleeper.Sleep(ctx, interval()); err != nil {
				return
			}

			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}()

	return ch
}

// jitteredCatchUp は、次の周期 catch-up までの待ち時間を返します。全接続が同じ時刻に
// EventLog を読みに行かないよう、固定周期に full jitter を上乗せします。
func jitteredCatchUp() time.Duration {
	return catchUpInterval + retry.Full(catchUpJitter)
}

// writeFailureReason は、書き込みの失敗を close の理由に写します。期限切れは追いつけない client、
// それ以外は既に居ない client として扱います。
func writeFailureReason(err error) string {
	var netErr net.Error
	if xerrors.As(err, &netErr) && netErr.Timeout() {
		return closeReasonSlowClient
	}

	return closeReasonClientGone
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

// control 指示の構築子。action と reason の対応はここが唯一の定義で、client 契約
// （docs/design/realtime-delivery.md §4.3）の reason code に 1 対 1 で対応します。
// STREAM_RECOVERY_FAILED は意図的に現れません（README「Reason codes this package sends」参照）。

// reconnectControl は、instance が停止に入ったので繋ぎ直すよう伝えます。
func reconnectControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.RECONNECT, Reason: gen.SERVERDRAINING}
}

// retryLaterControl は、送出が追いつかないので間を置いて繋ぎ直すよう伝えます。
func retryLaterControl() gen.ControlEvent {
	ms := int(retryAfterHint.Milliseconds())

	return gen.ControlEvent{Action: gen.RETRYLATER, Reason: gen.TEMPORARILYOVERLOADED, RetryAfterMs: &ms}
}

// reauthenticateControl は、接続の寿命が尽きたので新しい ticket で繋ぎ直すよう伝えます。
func reauthenticateControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.REAUTHENTICATE, Reason: gen.AUTHREFRESHREQUIRED}
}

// resyncControl は、cursor の続きが EventLog に無いので正本を取り直すよう伝えます。
func resyncControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.RESYNC, Reason: gen.CURSORTOOOLD}
}

// stopControl は、権利が取り下げられたので繋ぎ直さないよう伝えます。
func stopControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.STOP, Reason: gen.AUTHORIZATIONREVOKED}
}
