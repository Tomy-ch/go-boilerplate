package purchase

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/domain/service/membership"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/internal/usecase/purchase/event"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// DetailParam は、購入明細の入力（商品 ID と数量）です。
type DetailParam struct {
	ProductID uuid.UUID
	Quantity  int
}

// CreatePurchaseParams は、購入作成の入力パラメータです。
type CreatePurchaseParams struct {
	// UserID は、購入者（認証済みの内部ユーザー ID）です。
	UserID uuid.UUID
	// Details は、購入明細の配列です。
	Details []DetailParam
	// CouponID は、適用するクーポンの ID です。nil の場合は値引きを行いません。
	CouponID *uuid.UUID
}

// PurchaseView は、購入 1 件分のユースケース出力 DTO です。金額の表現は CancelPurchaseView を参照。
type PurchaseView struct {
	Code           string
	UserID         uuid.UUID
	StatusID       uuid.UUID
	SubtotalAmount int
	DiscountAmount int
	AppliedCoupon  *AppliedCouponView
	TaxAmount      int
	ShippingFee    int
	TotalAmount    int
	Details        []PurchaseDetailView
	OrderedAt      time.Time
}

// AppliedCouponView は、購入に適用したクーポンのユースケース出力 DTO です。
type AppliedCouponView struct {
	ID            uuid.UUID
	DiscountKind  string
	DiscountValue decimal.Decimal
	ScopeKind     string
	ScopeTargetID *uuid.UUID
}

// purchaseDraft は、購入作成のトランザクションへ持ち込む採番済みの入力です。
type purchaseDraft struct {
	purchaseID uuid.UUID
	code       string
	inputs     []purchase.DetailInput
	productIDs []uuid.UUID
}

// newPurchaseDraft は、購入・購入コード・各明細の ID を採番し、ドメイン入力と商品 ID 列を組み立てます。
func newPurchaseDraft(details []DetailParam) (*purchaseDraft, error) {
	purchaseID, err := uuid.New()
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to generate purchase id")
	}
	codeUUID, err := uuid.New()
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to generate purchase code")
	}

	draft := &purchaseDraft{
		purchaseID: purchaseID,
		code:       codeUUID.String(),
		inputs:     make([]purchase.DetailInput, len(details)),
		productIDs: make([]uuid.UUID, len(details)),
	}
	for i, d := range details {
		detailID, derr := uuid.New()
		if derr != nil {
			return nil, xerrors.Wrap(derr, "failed to generate purchase detail id")
		}
		draft.inputs[i] = purchase.DetailInput{ID: detailID, ProductID: d.ProductID, Quantity: d.Quantity}
		draft.productIDs[i] = d.ProductID
	}
	return draft, nil
}

func (u *usecase) CreatePurchase(ctx context.Context, params CreatePurchaseParams) (PurchaseView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	draft, err := newPurchaseDraft(params.Details)
	if err != nil {
		return PurchaseView{}, err
	}
	if derr := purchase.EnsureDistinctProducts(draft.inputs); derr != nil {
		return PurchaseView{}, derr
	}

	now := u.clock.Now()

	var (
		created       *purchase.Purchase
		appliedCoupon *coupon.Coupon
	)
	// 最外 tx の所有者は docs/spec/usecase/purchase.md 冒頭を参照。
	if txErr := u.txm.Do(ctx, func(ctx context.Context) error {
		entity, redeemed, cerr := u.createPurchaseInTx(ctx, params, draft, now)
		if cerr != nil {
			return cerr
		}
		created, appliedCoupon = entity, redeemed

		return nil
	}); txErr != nil {
		return PurchaseView{}, txErr
	}

	return toPurchaseView(created, appliedCoupon), nil
}

// applyRedeemedCoupon は、引き換えたクーポンの値引きを購入へ適用します。
// 対象明細の組み立てと拒否の条件は docs/spec/usecase/purchase.md の § クーポンの適用（CreatePurchase）を参照。
func applyRedeemedCoupon(entity *purchase.Purchase, redeemed *coupon.Coupon, products product.Products) error {
	if redeemed == nil {
		return nil
	}

	categories := make(map[uuid.UUID]uuid.UUID, len(products))
	for _, p := range products {
		categories[p.ID()] = p.Category().ID()
	}

	details := entity.Details()
	lines := make([]coupon.Line, len(details))
	for i, d := range details {
		lines[i] = coupon.NewLine(coupon.LineAttributes{
			ProductID:  d.ProductID(),
			CategoryID: categories[d.ProductID()],
			Subtotal:   d.LineTotal(),
		})
	}

	amount, err := redeemed.DiscountFor(lines)
	if err != nil {
		return err
	}

	return entity.ApplyCoupon(redeemed.ID(), amount)
}

// ensurePurchaserActive は、購入者を共有ロック付きで読み出し、購入してよい状態かの判定を
// ドメインサービスへ委ねます。退会との直列化・エラー方針は docs/spec/usecase/purchase.md の
// Workflow を参照。
func (u *usecase) ensurePurchaserActive(ctx context.Context, userID uuid.UUID) error {
	purchaser, err := u.userLock.LockShareByID(ctx, userID)
	if err != nil {
		if xerrors.Is(err, apperror.ErrNotFound) {
			return membership.ErrPurchaserWithdrawn
		}
		return err
	}
	return membership.EnsurePurchasable(purchaser)
}

// toAppliedCouponView は、適用したクーポンを出力 DTO の語彙へ写します。未適用の場合は nil です。
func toAppliedCouponView(c *coupon.Coupon) *AppliedCouponView {
	if c == nil {
		return nil
	}

	return &AppliedCouponView{
		ID:            c.ID(),
		DiscountKind:  c.Discount().Kind().Name(),
		DiscountValue: c.Discount().Value(),
		ScopeKind:     c.Scope().Kind().Name(),
		ScopeTargetID: c.Scope().TargetID(),
	}
}

func toPurchaseView(p *purchase.Purchase, applied *coupon.Coupon) PurchaseView {
	details := p.Details()
	views := make([]PurchaseDetailView, len(details))
	for i, d := range details {
		views[i] = PurchaseDetailView{
			ProductID: d.ProductID(),
			Quantity:  d.Quantity(),
			UnitPrice: d.UnitPrice().Decimal(),
		}
	}
	return PurchaseView{
		Code:           p.Code(),
		UserID:         p.UserID(),
		StatusID:       p.StatusID(),
		SubtotalAmount: p.SubtotalAmount(),
		DiscountAmount: p.DiscountAmount(),
		AppliedCoupon:  toAppliedCouponView(applied),
		TaxAmount:      p.TaxAmount(),
		ShippingFee:    p.ShippingFee(),
		TotalAmount:    p.TotalAmount(),
		Details:        views,
		OrderedAt:      p.OrderedAt(),
	}
}

// createPurchaseInTx は、購入作成のトランザクション本体です。
//
// ロック順序（ユーザー行 → クーポン行 → 商品行、id 昇順）は docs/spec/usecase/purchase.md の
// § クーポンの適用（CreatePurchase）を参照。書き込み後は Repository 経由で再検証します
// （internal/usecase/README.md の Verifying infrastructure against the domain）。
func (u *usecase) createPurchaseInTx(
	ctx context.Context, params CreatePurchaseParams, draft *purchaseDraft, now time.Time,
) (*purchase.Purchase, *coupon.Coupon, error) {
	if uerr := u.ensurePurchaserActive(ctx, params.UserID); uerr != nil {
		return nil, nil, uerr
	}

	redeemed, rerr := u.redeemRequestedCoupon(ctx, params, now)
	if rerr != nil {
		return nil, nil, rerr
	}

	products, lerr := u.productRepo.LockByIDs(ctx, draft.productIDs)
	if lerr != nil {
		return nil, nil, lerr
	}
	locked := make([]purchase.LockedProduct, len(products))
	for i, p := range products {
		locked[i] = purchase.NewLockedProduct(p.ID(), p.Price(), p.Quantity(), p.IsDiscontinued())
	}

	entity, nerr := purchase.New(draft.purchaseID, draft.code, params.UserID, draft.inputs, locked)
	if nerr != nil {
		return nil, nil, nerr
	}
	if aerr := applyRedeemedCoupon(entity, redeemed, products); aerr != nil {
		return nil, nil, aerr
	}

	// 充足（在庫超過が無いこと）は直前の purchase.New が locked と突き合わせて検証済み。
	if serr := u.applyStockDelta(ctx, products, entity.Details(), -1); serr != nil {
		return nil, nil, serr
	}
	if cerr := u.repo.Create(ctx, entity); cerr != nil {
		return nil, nil, cerr
	}
	if uerr := u.markCouponUsed(ctx, redeemed, now); uerr != nil {
		return nil, nil, uerr
	}

	reread, frerr := u.repo.FindByID(ctx, draft.purchaseID)
	if frerr != nil {
		return nil, nil, frerr
	}

	if eerr := u.emitCreated(ctx, reread); eerr != nil {
		return nil, nil, eerr
	}

	return reread, redeemed, nil
}

// emitCreated は、購入作成のイベントを outbox へ積みます。受け取るのは書き込み後に読み直した集約です
// （順序の理由は docs/spec/usecase/purchase.md の Workflow ⑥ を参照）。
func (u *usecase) emitCreated(ctx context.Context, entity *purchase.Purchase) error {
	payload, err := event.BuildCreated(entity)
	if err != nil {
		return err
	}

	if _, eerr := u.emit.Emit(ctx, outbox.EmitInput{
		AggregateType: aggregateType,
		AggregateID:   entity.ID().String(),
		EventType:     event.TypeCreated,
		Payload:       payload,
		Channel:       outboxbndry.ChannelHTTP,
	}); eerr != nil {
		return eerr
	}

	return nil
}
