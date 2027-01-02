// Package purchase は、購入詳細クエリサービス（query.PurchaseDetailQueryService）の RDB 実装を提供します。
package purchase

import (
	"context"

	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gorm"
)

type (
	service struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	purchaseDetailItemRow struct {
		model.PurchaseDetail

		ProductName string `gorm:"column:product_name"`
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

	q := daoquery.Use(driver.Gorm(ctx, s.db))
	row, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_detail.find_by_user_and_code")).
		Joins(q.Purchase.Status, q.Purchase.Coupon).
		Where(q.Purchase.Code.Eq(code), q.Purchase.UserID.Eq(userID)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if row.Status == nil {
		return nil, pgerror.NormalizeError(gorm.ErrRecordNotFound)
	}

	var itemRows []purchaseDetailItemRow
	err = q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_detail.find_items")).
		Select(q.PurchaseDetail.ALL, q.Product.Name.As("product_name")).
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
		StatusCode:     int(row.Status.Code),
		StatusName:     row.Status.Name,
		SubtotalAmount: row.SubtotalAmount,
		DiscountAmount: row.DiscountAmount,
		AppliedCoupon:  toAppliedCoupon(row.Coupon),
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
func toAppliedCoupon(coupon *model.Coupon) *query.AppliedCouponReadModel {
	if coupon == nil {
		return nil
	}

	return &query.AppliedCouponReadModel{
		ID:                coupon.ID,
		DiscountKind:      int(coupon.DiscountKind),
		DiscountValue:     coupon.DiscountValue,
		DiscountMaxAmount: coupon.DiscountMaxAmount,
		ScopeKind:         int(coupon.ScopeKind),
		ScopeTargetID:     coupon.ScopeTargetID,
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
