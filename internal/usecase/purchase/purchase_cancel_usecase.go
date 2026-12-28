package purchase

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/purchase"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/internal/usecase/purchase/event"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// CancelPurchaseParams は、購入キャンセルの入力パラメータです。
type CancelPurchaseParams struct {
	// PurchaseCode は、キャンセル対象の購入コードです。
	PurchaseCode string
	// UserID は、キャンセルを要求した認証済みの内部ユーザー ID です。所有権の検証に用います。
	UserID uuid.UUID
}

// CancelPurchaseView は、キャンセル後の購入 1 件分のユースケース出力 DTO です。ステータスは購入ステータス
// マスタで解決済みの ID と名称、CanceledAt はキャンセル日時です。金額はすべて USD セント単位の整数です。
type CancelPurchaseView struct {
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
	CanceledAt     *time.Time
}

func (u *usecase) CancelPurchase(ctx context.Context, params CancelPurchaseParams) (CancelPurchaseView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	var detail *purchase.Detail
	// 二重キャンセル対策は docs/spec/usecase/purchase.md § PATCH キャンセル を参照。
	if txErr := u.txm.Do(ctx, func(ctx context.Context) error {
		reread, cerr := u.cancelPurchaseInTx(ctx, params)
		if cerr != nil {
			return cerr
		}
		detail = reread

		return nil
	}); txErr != nil {
		return CancelPurchaseView{}, txErr
	}

	return toCancelPurchaseView(detail), nil
}

func toCancelPurchaseView(d *purchase.Detail) CancelPurchaseView {
	views := make([]PurchaseDetailView, len(d.Details))
	for i, detail := range d.Details {
		views[i] = PurchaseDetailView{
			ProductID: detail.ProductID(),
			Quantity:  detail.Quantity(),
			UnitPrice: detail.UnitPrice().Decimal(),
		}
	}
	return CancelPurchaseView{
		Code:           d.Code,
		UserID:         d.UserID,
		StatusID:       d.StatusID,
		StatusCode:     d.StatusCode,
		StatusName:     d.StatusName,
		SubtotalAmount: d.SubtotalAmount,
		TaxAmount:      d.TaxAmount,
		ShippingFee:    d.ShippingFee,
		TotalAmount:    d.TotalAmount,
		Details:        views,
		OrderedAt:      d.OrderedAt,
		CanceledAt:     d.CanceledAt,
	}
}

// cancelPurchaseInTx は、購入キャンセルのトランザクション本体です。
//
// ロック順序（購入行 → クーポン行 → 商品行、id 昇順）は docs/spec/usecase/purchase.md の
// § クーポンの返却（CancelPurchase）を参照。
func (u *usecase) cancelPurchaseInTx(ctx context.Context, params CancelPurchaseParams) (*purchase.Detail, error) {
	locked, lerr := u.repo.LockByCode(ctx, params.PurchaseCode)
	if lerr != nil {
		return nil, lerr
	}
	now := u.clock.Now()

	// 存在秘匿のため NotFound へ畳む理由は CancelPurchase の doc コメントを参照。
	if locked.UserID() != params.UserID {
		return nil, xerrors.Wrap(apperror.ErrNotFound, "purchase not found")
	}

	domainEvent, cerr := locked.Cancel(now)
	if cerr != nil {
		return nil, cerr
	}

	if rerr := u.restoreCoupon(ctx, locked.CouponID(), now); rerr != nil {
		return nil, rerr
	}

	if serr := u.restoreStock(ctx, locked.Details()); serr != nil {
		return nil, serr
	}

	if perr := u.repo.UpdateCancelled(ctx, locked); perr != nil {
		return nil, perr
	}

	payload, berr := event.BuildCanceled(locked)
	if berr != nil {
		return nil, berr
	}
	eventType, terr := event.WireType(domainEvent.Type())
	if terr != nil {
		return nil, terr
	}
	if _, eerr := u.emit.Emit(ctx, outbox.EmitInput{
		AggregateType: aggregateType,
		AggregateID:   locked.ID().String(),
		EventType:     eventType,
		Payload:       payload,
		Channel:       outboxbndry.ChannelHTTP,
	}); eerr != nil {
		return nil, eerr
	}

	return u.repo.FindDetailByID(ctx, locked.ID())
}
