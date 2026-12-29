// Package purchase は、購入詳細クエリサービス（query.PurchaseDetailQueryService）の RDB 実装を提供します。
package purchase

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/lexicon/money"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gorm"
)

type (
	service struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	purchaseDetailRow struct {
		ID                      uuid.UUID        `gorm:"column:id"`
		Code                    string           `gorm:"column:code"`
		UserID                  uuid.UUID        `gorm:"column:user_id"`
		StatusID                uuid.UUID        `gorm:"column:status_id"`
		StatusCode              int16            `gorm:"column:status_code"`
		StatusName              string           `gorm:"column:status_name"`
		SubtotalAmount          int64            `gorm:"column:subtotal_amount"`
		TaxAmount               int64            `gorm:"column:tax_amount"`
		ShippingFee             int64            `gorm:"column:shipping_fee"`
		TotalAmount             int64            `gorm:"column:total_amount"`
		OrderedAt               time.Time        `gorm:"column:ordered_at"`
		PaidAt                  *time.Time       `gorm:"column:paid_at"`
		CanceledAt              *time.Time       `gorm:"column:canceled_at"`
		DiscountAmount          int64            `gorm:"column:discount_amount"`
		CouponID                *uuid.UUID       `gorm:"column:coupon_id"`
		CouponDiscountKind      *int16           `gorm:"column:coupon_discount_kind"`
		CouponDiscountValue     *decimal.Decimal `gorm:"column:coupon_discount_value"`
		CouponDiscountMaxAmount *int64           `gorm:"column:coupon_discount_max_amount"`
		CouponScopeKind         *int16           `gorm:"column:coupon_scope_kind"`
		CouponScopeTargetID     *uuid.UUID       `gorm:"column:coupon_scope_target_id"`
	}

	purchaseDetailItemRow struct {
		ProductID   uuid.UUID       `gorm:"column:product_id"`
		ProductName string          `gorm:"column:product_name"`
		Quantity    int32           `gorm:"column:quantity"`
		UnitPrice   decimal.Decimal `gorm:"column:unit_price"`
	}
)

// New は、購入詳細クエリサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.PurchaseDetailQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindDetailByUserAndCode は、購入の本体と明細の固定 2 クエリで構成します。
// 所有権と 0 行の扱いは docs/spec/usecase/purchase.md の GET 詳細を参照。
func (s *service) FindDetailByUserAndCode(ctx context.Context, userID uuid.UUID, code string) (*query.PurchaseDetailReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []purchaseDetailRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_detail.find_by_user_and_code")).
		Select(
			q.Purchase.ID, q.Purchase.Code, q.Purchase.UserID,
			q.PurchaseStatus.ID.As("status_id"), q.PurchaseStatus.Code.As("status_code"), q.PurchaseStatus.Name.As("status_name"),
			q.Purchase.SubtotalAmount, q.Purchase.TaxAmount, q.Purchase.ShippingFee, q.Purchase.TotalAmount,
			q.Purchase.OrderedAt, q.Purchase.PaidAt, q.Purchase.CanceledAt, q.Purchase.DiscountAmount,
			q.Coupon.ID.As("coupon_id"), q.Coupon.DiscountKind.As("coupon_discount_kind"), q.Coupon.DiscountValue.As("coupon_discount_value"),
			q.Coupon.DiscountMaxAmount.As("coupon_discount_max_amount"),
			q.Coupon.ScopeKind.As("coupon_scope_kind"), q.Coupon.ScopeTargetID.As("coupon_scope_target_id"),
		).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		LeftJoin(q.Coupon, q.Purchase.CouponID.EqCol(q.Coupon.ID)).
		Where(q.Purchase.Code.Eq(code), q.Purchase.UserID.Eq(userID)).
		Limit(1).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, pgerror.NormalizeError(gorm.ErrRecordNotFound)
	}
	row := rows[0]

	var itemRows []purchaseDetailItemRow
	err = q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_detail.find_items")).
		Select(q.PurchaseDetail.ProductID, q.Product.Name.As("product_name"), q.PurchaseDetail.Quantity, q.PurchaseDetail.UnitPrice).
		Join(q.Product, q.PurchaseDetail.ProductID.EqCol(q.Product.ID)).
		Where(q.PurchaseDetail.PurchaseID.Eq(row.ID)).
		Order(q.PurchaseDetail.ID).
		Scan(&itemRows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	items, err := toPurchaseDetailItems(itemRows)
	if err != nil {
		return nil, err
	}

	return &query.PurchaseDetailReadModel{
		ID:             row.ID,
		Code:           row.Code,
		UserID:         row.UserID,
		StatusID:       row.StatusID,
		StatusCode:     int(row.StatusCode),
		StatusName:     row.StatusName,
		SubtotalAmount: row.SubtotalAmount,
		DiscountAmount: row.DiscountAmount,
		AppliedCoupon:  toAppliedCoupon(&row),
		TaxAmount:      row.TaxAmount,
		ShippingFee:    row.ShippingFee,
		TotalAmount:    row.TotalAmount,
		Items:          items,
		OrderedAt:      row.OrderedAt,
		PaidAt:         row.PaidAt,
		CanceledAt:     row.CanceledAt,
	}, nil
}

// toAppliedCoupon は、結合で解決したクーポンの 2 軸を読み取りモデルへ写します。
// クーポンを適用していない購入は結合先が無いため nil を返します。
func toAppliedCoupon(row *purchaseDetailRow) *query.AppliedCouponReadModel {
	if row.CouponID == nil {
		return nil
	}

	return &query.AppliedCouponReadModel{
		ID:                *row.CouponID,
		DiscountKind:      int(*row.CouponDiscountKind),
		DiscountValue:     *row.CouponDiscountValue,
		DiscountMaxAmount: row.CouponDiscountMaxAmount,
		ScopeKind:         int(*row.CouponScopeKind),
		ScopeTargetID:     row.CouponScopeTargetID,
	}
}

// toPurchaseDetailItems は、明細行を読み取りモデルへ変換します。単価は価格スケール（ドル decimal）で、
// 値オブジェクト再構築に失敗した行は内部エラーへ正規化します。
func toPurchaseDetailItems(rows []purchaseDetailItemRow) ([]query.PurchaseDetailItem, error) {
	items := make([]query.PurchaseDetailItem, len(rows))
	for i, r := range rows {
		unitPrice, perr := money.NewPrice(r.UnitPrice)
		if perr != nil {
			return nil, pgerror.NormalizeReconstructError(perr)
		}
		items[i] = query.PurchaseDetailItem{
			ProductID:   r.ProductID,
			ProductName: r.ProductName,
			Quantity:    int(r.Quantity),
			UnitPrice:   unitPrice,
		}
	}
	return items, nil
}
