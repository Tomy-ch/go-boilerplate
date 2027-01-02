package stream

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/internal/controller/stream/gen"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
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
// 重複と後戻りがあってもよく、どちらも待っている位置を下げません（ADR-0077）。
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
