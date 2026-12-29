package purchase

import (
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
)

// PurchaseDetailView は、購入明細のユースケース出力 DTO です。UnitPrice は価格スケール（ドル decimal）です。
type PurchaseDetailView struct {
	ProductID uuid.UUID
	Quantity  int
	UnitPrice decimal.Decimal
}

// AppliedCouponView は、購入に適用したクーポンのユースケース出力 DTO です。
type AppliedCouponView struct {
	ID            uuid.UUID
	DiscountKind  string
	DiscountValue decimal.Decimal
	// DiscountMaxAmount は、1 回に引ける額の上限（USD セント）です。上限が無い場合は nil です。
	DiscountMaxAmount *int64
	ScopeKind         string
	ScopeTargetID     *uuid.UUID
}

func toPurchaseDetailViews(details []purchase.PurchaseDetail) []PurchaseDetailView {
	views := make([]PurchaseDetailView, len(details))
	for i, d := range details {
		views[i] = PurchaseDetailView{
			ProductID: d.ProductID(),
			Quantity:  d.Quantity(),
			UnitPrice: d.UnitPrice().Decimal(),
		}
	}
	return views
}
