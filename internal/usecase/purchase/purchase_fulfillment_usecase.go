package purchase

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/internal/usecase/purchase/event"
	"go-boilerplate/pkg/uuid"
)

// ShipPurchaseView は、発送後の購入 1 件分のユースケース出力 DTO です。ShippedAt は発送日時です。
// ステータス・金額の表現は CancelPurchaseView を参照。
type ShipPurchaseView struct {
	Code           string
	UserID         uuid.UUID
	StatusID       uuid.UUID
	StatusCode     int
	StatusName     string
	SubtotalAmount int
	TaxAmount      int
	ShippingFee    int
	TotalAmount    int
	Details        []PurchaseDetailView
	OrderedAt      time.Time
	ShippedAt      *time.Time
}

// DeliverPurchaseView は、配達完了後の購入 1 件分のユースケース出力 DTO です。DeliveredAt は配達日時です。
// ステータス・金額の表現は CancelPurchaseView を参照。
type DeliverPurchaseView struct {
	Code           string
	UserID         uuid.UUID
	StatusID       uuid.UUID
	StatusCode     int
	StatusName     string
	SubtotalAmount int
	TaxAmount      int
	ShippingFee    int
	TotalAmount    int
	Details        []PurchaseDetailView
	OrderedAt      time.Time
	DeliveredAt    *time.Time
}

func (u *usecase) ShipPurchase(
	ctx context.Context, authn *auth.Authn, purchaseCode string,
) (ShipPurchaseView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if authn == nil {
		return ShipPurchaseView{}, apperror.ErrUnauthenticated
	}
	// 管理者専用・所有者不問の根拠は docs/spec/usecase/purchase.md § PATCH 発送 を参照。
	if err := u.authorizer.Authorize(
		ctx, authn, authz.ActionPurchaseShip, authz.NewResource("purchase", nil),
	); err != nil {
		return ShipPurchaseView{}, err
	}

	var detail *purchase.Detail
	// 二重発送対策は docs/spec/usecase/purchase.md § PATCH 発送 を参照。
	if txErr := u.txm.Do(ctx, func(ctx context.Context) error {
		locked, lerr := u.repo.LockByCode(ctx, purchaseCode)
		if lerr != nil {
			return lerr
		}
		now := u.clock.Now()

		domainEvent, serr := locked.Ship(now)
		if serr != nil {
			return serr
		}

		if uerr := u.repo.UpdateShipped(ctx, locked); uerr != nil {
			return uerr
		}

		payload, berr := event.BuildShipped(locked)
		if berr != nil {
			return berr
		}
		eventType, terr := event.WireType(domainEvent.Type())
		if terr != nil {
			return terr
		}
		if _, eerr := u.emit.Emit(ctx, outbox.EmitInput{
			AggregateType: aggregateType,
			AggregateID:   locked.ID().String(),
			EventType:     eventType,
			Payload:       payload,
			Channel:       outboxbndry.ChannelHTTP,
		}); eerr != nil {
			return eerr
		}

		reread, rerr := u.repo.FindDetailByID(ctx, locked.ID())
		if rerr != nil {
			return rerr
		}
		detail = reread
		return nil
	}); txErr != nil {
		return ShipPurchaseView{}, txErr
	}

	return toShipPurchaseView(detail), nil
}

func (u *usecase) DeliverPurchase(
	ctx context.Context, authn *auth.Authn, purchaseCode string,
) (DeliverPurchaseView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if authn == nil {
		return DeliverPurchaseView{}, apperror.ErrUnauthenticated
	}
	// 管理者専用・所有者不問の根拠は docs/spec/usecase/purchase.md § PATCH 発送 を参照。
	if err := u.authorizer.Authorize(
		ctx, authn, authz.ActionPurchaseDeliver, authz.NewResource("purchase", nil),
	); err != nil {
		return DeliverPurchaseView{}, err
	}

	var detail *purchase.Detail
	// 二重配達対策は docs/spec/usecase/purchase.md § PATCH 配達完了 を参照。
	if txErr := u.txm.Do(ctx, func(ctx context.Context) error {
		locked, lerr := u.repo.LockByCode(ctx, purchaseCode)
		if lerr != nil {
			return lerr
		}
		now := u.clock.Now()

		domainEvent, derr := locked.Deliver(now)
		if derr != nil {
			return derr
		}

		if uerr := u.repo.UpdateDelivered(ctx, locked); uerr != nil {
			return uerr
		}

		payload, berr := event.BuildDelivered(locked)
		if berr != nil {
			return berr
		}
		eventType, terr := event.WireType(domainEvent.Type())
		if terr != nil {
			return terr
		}
		if _, eerr := u.emit.Emit(ctx, outbox.EmitInput{
			AggregateType: aggregateType,
			AggregateID:   locked.ID().String(),
			EventType:     eventType,
			Payload:       payload,
			Channel:       outboxbndry.ChannelHTTP,
		}); eerr != nil {
			return eerr
		}

		reread, rerr := u.repo.FindDetailByID(ctx, locked.ID())
		if rerr != nil {
			return rerr
		}
		detail = reread
		return nil
	}); txErr != nil {
		return DeliverPurchaseView{}, txErr
	}

	return toDeliverPurchaseView(detail), nil
}

func toShipPurchaseView(d *purchase.Detail) ShipPurchaseView {
	return ShipPurchaseView{
		Code:           d.Code,
		UserID:         d.UserID,
		StatusID:       d.StatusID,
		StatusCode:     d.StatusCode,
		StatusName:     d.StatusName,
		SubtotalAmount: d.SubtotalAmount,
		TaxAmount:      d.TaxAmount,
		ShippingFee:    d.ShippingFee,
		TotalAmount:    d.TotalAmount,
		Details:        toPurchaseDetailViews(d.Details),
		OrderedAt:      d.OrderedAt,
		ShippedAt:      d.ShippedAt,
	}
}

func toDeliverPurchaseView(d *purchase.Detail) DeliverPurchaseView {
	return DeliverPurchaseView{
		Code:           d.Code,
		UserID:         d.UserID,
		StatusID:       d.StatusID,
		StatusCode:     d.StatusCode,
		StatusName:     d.StatusName,
		SubtotalAmount: d.SubtotalAmount,
		TaxAmount:      d.TaxAmount,
		ShippingFee:    d.ShippingFee,
		TotalAmount:    d.TotalAmount,
		Details:        toPurchaseDetailViews(d.Details),
		OrderedAt:      d.OrderedAt,
		DeliveredAt:    d.DeliveredAt,
	}
}
