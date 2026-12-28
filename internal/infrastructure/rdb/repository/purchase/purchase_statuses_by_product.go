package purchase

import (
	"context"

	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen"
)

// FindStatusesByProductID は、指定商品を明細に持つ購入が取っているステータスを重複なく取得します。
// 進行中かどうかでは絞り込みません。
func (r *repository) FindStatusesByProductID(ctx context.Context, productID uuid.UUID) ([]purchase.Status, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase.find_statuses_by_product_id")).
		Select(q.PurchaseStatus.Code).
		Where(gen.Exists(q.Purchase.WithContext(ctx).
			Select(q.Purchase.ID).
			Join(q.PurchaseDetail, q.Purchase.ID.EqCol(q.PurchaseDetail.PurchaseID)).
			Where(q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID), q.PurchaseDetail.ProductID.Eq(productID)))).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToStatuses(rows)
}
