//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package realtime

import (
	"context"
	"time"

	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

const (
	// RevocationMargin は、失効の時刻より後に発行された ticket も無効にする幅です
	// （docs/design/realtime-delivery.md §2.4）。
	RevocationMargin = 2 * time.Minute
	// RevocationRetention は、失効の記録を保持する期間です。
	RevocationRetention = 2 * time.Hour
	// MaxIssueRequestTimeout は、ticket を発行する要求に許す制限時間の上限です。
	MaxIssueRequestTimeout = 90 * time.Second
)

// AccessRevoker は、feature が subject の destination への権利を取り下げたときに呼ぶ失効の seam です。
// この service の中で起きた失効は即時に伝わり（ADR-0078）、IdP 側の失効はここを通りません。
type AccessRevoker interface {
	// Revoke は、subject へ destination に対して発行済みの ticket と、この後 RevocationMargin の間に
	// 発行される ticket を無効にしたうえで、
	// 開いている接続を閉じるよう各 instance へ伝えます。該当する ticket や接続が無くてもエラーになりません。
	// 無効化が先で、通知に失敗しても無効化は成立しています（順序の根拠は README / ADR-0078）。
	Revoke(ctx context.Context, subject string, destination rt.StreamID) error
}

type accessRevoker struct {
	tickets  rt.StreamTicketStore
	notifier rt.RevocationNotifier
	clock    clock.Clock
	tracer   observability.LayerTracer
}

// NewAccessRevoker は、AccessRevoker を生成します。
func NewAccessRevoker(
	tickets rt.StreamTicketStore,
	notifier rt.RevocationNotifier,
	clk clock.Clock,
	tf observability.TracerFactory,
) AccessRevoker {
	return &accessRevoker{tickets: tickets, notifier: notifier, clock: clk, tracer: tf.Usecase()}
}

func (r *accessRevoker) Revoke(ctx context.Context, subject string, destination rt.StreamID) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	now := r.clock.Now()
	if err := r.tickets.Invalidate(ctx, rt.TicketRevocation{
		Subject:      subject,
		Destination:  destination,
		RevokedUntil: now.Add(RevocationMargin),
		ExpiresAt:    now.Add(RevocationRetention),
	}); err != nil {
		return err
	}

	return r.notifier.NotifyRevoked(ctx, subject, destination)
}
