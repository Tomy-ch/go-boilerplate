// Package summary は、購入集計クエリサービス（query.PurchaseSummaryQueryService）の RDB 実装を提供します。
package summary

import (
	"context"
	"time"

	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen"
)

type (
	service struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	statusSummaryRow struct {
		StatusID      uuid.UUID `gorm:"column:status_id"`
		StatusCode    int16     `gorm:"column:status_code"`
		StatusName    string    `gorm:"column:status_name"`
		PurchaseCount int64     `gorm:"column:purchase_count"`
		TotalAmount   int64     `gorm:"column:total_amount"`
	}

	itemsTotalRow struct {
		ItemsTotal decimal.Decimal `gorm:"column:items_total"`
	}

	itemSummaryRow struct {
		CategoryName string          `gorm:"column:category_name"`
		ProductID    uuid.UUID       `gorm:"column:product_id"`
		ProductName  string          `gorm:"column:product_name"`
		ItemsTotal   decimal.Decimal `gorm:"column:items_total"`
	}
)

// New は、購入集計クエリサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.PurchaseSummaryQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

// SummarizeByUserID は、認証主体（userID）の購入をステータス単位に集計して購入ステータスマスタの表示順で返します。
// 対象がない場合は空スライスを返します。
func (s *service) SummarizeByUserID(
	ctx context.Context, userID uuid.UUID, window timewindow.Window,
) ([]query.PurchaseStatusSummaryReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []statusSummaryRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_summary.summarize_by_user_id")).
		Select(
			q.PurchaseStatus.ID.As("status_id"), q.PurchaseStatus.Code.As("status_code"), q.PurchaseStatus.Name.As("status_name"),
			q.Purchase.ID.Count().As("purchase_count"), daoexpr.SumBigint(q.Purchase.TotalAmount).As("total_amount"),
		).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(q.Purchase.UserID.Eq(userID), q.Purchase.CanceledAt.IsNull()).
		Where(orderedWithin(q, window.After(), window.Before())...).
		Group(q.PurchaseStatus.ID).
		Order(q.PurchaseStatus.SortKey).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	results := make([]query.PurchaseStatusSummaryReadModel, len(rows))
	for i, row := range rows {
		results[i] = query.PurchaseStatusSummaryReadModel{
			StatusID:    row.StatusID,
			StatusCode:  int(row.StatusCode),
			StatusName:  row.StatusName,
			Count:       row.PurchaseCount,
			TotalAmount: row.TotalAmount,
		}
	}
	return results, nil
}

// SumItemsByUserID は、認証主体（userID）の購入明細の金額合計を価格スケールの decimal で返します。
// 対象がない場合はゼロ値を返します。
func (s *service) SumItemsByUserID(
	ctx context.Context, userID uuid.UUID, window timewindow.Window,
) (decimal.Decimal, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var row itemsTotalRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_summary.sum_items_by_user_id")).
		Select(daoexpr.SumProduct(q.PurchaseDetail.UnitPrice, q.PurchaseDetail.Quantity).As("items_total")).
		Join(q.Purchase, q.PurchaseDetail.PurchaseID.EqCol(q.Purchase.ID)).
		Where(q.Purchase.UserID.Eq(userID), q.Purchase.CanceledAt.IsNull()).
		Where(orderedWithin(q, window.After(), window.Before())...).
		Scan(&row)
	if err != nil {
		return decimal.Decimal{}, pgerror.NormalizeError(err)
	}
	return row.ItemsTotal, nil
}

// SummarizeItemsByProductByUserID は、認証主体（userID）の購入明細を商品単位に集計して返します。
// 対象がない場合は空スライスを返します。
func (s *service) SummarizeItemsByProductByUserID(
	ctx context.Context, userID uuid.UUID, window timewindow.Window,
) ([]query.PurchaseItemSummaryReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []itemSummaryRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_summary.summarize_items_by_product")).
		Select(
			q.ProductCategory.Name.As("category_name"), q.Product.ID.As("product_id"), q.Product.Name.As("product_name"),
			daoexpr.SumProduct(q.PurchaseDetail.UnitPrice, q.PurchaseDetail.Quantity).As("items_total"),
		).
		Join(q.Purchase, q.PurchaseDetail.PurchaseID.EqCol(q.Purchase.ID)).
		Join(q.Product, q.PurchaseDetail.ProductID.EqCol(q.Product.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(q.Purchase.UserID.Eq(userID), q.Purchase.CanceledAt.IsNull()).
		Where(orderedWithin(q, window.After(), window.Before())...).
		Group(q.ProductCategory.ID, q.Product.ID).
		Order(q.ProductCategory.SortKey, q.Product.Name, q.Product.ID).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	results := make([]query.PurchaseItemSummaryReadModel, len(rows))
	for i, row := range rows {
		results[i] = query.PurchaseItemSummaryReadModel{
			CategoryName: row.CategoryName,
			ProductID:    row.ProductID,
			ProductName:  row.ProductName,
			ItemsTotal:   row.ItemsTotal,
		}
	}
	return results, nil
}

// orderedWithin は、注文日時が after 以降、before より前の購入に絞る条件を返します。nil の側では絞りません。
func orderedWithin(q *daoquery.Query, after, before *time.Time) []gen.Condition {
	var out []gen.Condition
	if after != nil {
		out = append(out, q.Purchase.OrderedAt.Gte(*after))
	}
	if before != nil {
		out = append(out, q.Purchase.OrderedAt.Lt(*before))
	}
	return out
}
