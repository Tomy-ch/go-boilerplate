package stream

import (
	"context"
	"net"
	"time"

	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// pump は、確定済みの接続へ書き続けます。戻るときが接続の終わりです。
// 指示は event より先に届けます — STOP が満杯の buffer の後ろで待つ状態を作らないためです。
func (r *Registry) pump(ctx context.Context, conn *connection, w *sseWriter) {
	heartbeat := startTicker(ctx, r.sleeper, func() time.Duration { return heartbeatInterval })
	lifetime := startTicker(ctx, r.sleeper, func() time.Duration { return maxConnectionLifetime })

	for {
		if ev, ok := conn.takeControl(); ok {
			_ = w.writeControl(ev)

			return
		}

		select {
		case ev := <-conn.control:
			_ = w.writeControl(ev)

			return
		case e := <-conn.events:
			if !r.deliver(ctx, conn, w, e) {
				return
			}
		case <-heartbeat:
			if !r.writeOrClose(conn, w.writeHeartbeat()) {
				return
			}
		case <-lifetime:
			_ = w.writeControl(reauthenticateControl())
			conn.close(closeReasonLifetime)

			return
		case <-conn.quit:
			if ev, ok := conn.takeControl(); ok {
				_ = w.writeControl(ev)
			}

			return
		case <-ctx.Done():
			conn.close(closeReasonCanceled)

			return
		}
	}
}

// deliver は、1 件の event を short span で包んで書き出します。span の親はこの接続で、
// event を生んだ command の trace へは link を張ります（長寿命の接続をその子にしないため。
// docs/design/realtime-delivery.md §3.4）。
func (r *Registry) deliver(ctx context.Context, conn *connection, w *sseWriter, e rt.DeliveryEvent) bool {
	ctx, endSpan := r.tracer.StartWithLink(ctx, e.Origin)
	defer endSpan()

	if !r.writeOrClose(conn, w.writeEvent(e)) {
		return false
	}

	// 発生から書き終わりまで。2 つの instance をまたぐので時計のずれを含みます。
	r.metrics.DeliveryLatency(ctx, float64(time.Since(e.OccurredAt).Milliseconds()))

	return true
}

// writeOrClose は、書き込みの結果を接続の継続可否に変えます。失敗は client 側の事情なので、
// 期限切れか切断かだけを記録して閉じます。
func (r *Registry) writeOrClose(conn *connection, err error) bool {
	if err == nil {
		return true
	}

	conn.close(writeFailureReason(err))

	return false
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
