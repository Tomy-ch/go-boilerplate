// Package dashboard は、admin ダッシュボード横断集計クエリサービス（query.DashboardQueryService）の RDB 実装を提供します。
package dashboard

import (
	"context"
	"time"

	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/dashboard/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen"
)

type service struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

type salesRow struct {
	SalesAmount int64 `gorm:"column:sales_amount"`
	SalesCount  int64 `gorm:"column:sales_count"`
}

type purchaseStatusCountRow struct {
	StatusID      uuid.UUID `gorm:"column:status_id"`
	StatusCode    int16     `gorm:"column:status_code"`
	StatusName    string    `gorm:"column:status_name"`
	PurchaseCount int64     `gorm:"column:purchase_count"`
}

// New は、admin ダッシュボード横断集計クエリサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.DashboardQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

// SummarizeSales は、指定期間に注文された購入の売上合計と件数を返します。
// キャンセル済みの購入は除外し、未払いの購入は含めます。
func (s *service) SummarizeSales(ctx context.Context, window timewindow.Window) (query.SalesResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var row salesRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "dashboard.summarize_sales")).
		Select(daoexpr.SumBigint(q.Purchase.TotalAmount).As("sales_amount"), q.Purchase.ID.Count().As("sales_count")).
		Where(q.Purchase.CanceledAt.IsNull()).
		Where(orderedWithin(q, window.After(), window.Before())...).
		Scan(&row)
	if err != nil {
		return query.SalesResult{}, pgerror.NormalizeError(err)
	}

	return query.SalesResult{Amount: row.SalesAmount, Count: row.SalesCount}, nil
}

// CountPurchasesByStatus は、指定期間に注文された購入のステータス別件数を返します。
func (s *service) CountPurchasesByStatus(
	ctx context.Context, window timewindow.Window,
) ([]query.PurchaseStatusCountResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []purchaseStatusCountRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "dashboard.count_purchases_by_status")).
		Select(
			q.PurchaseStatus.ID.As("status_id"), q.PurchaseStatus.Code.As("status_code"), q.PurchaseStatus.Name.As("status_name"),
			q.Purchase.ID.Count().As("purchase_count"),
		).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(orderedWithin(q, window.After(), window.Before())...).
		Group(q.PurchaseStatus.ID).
		Order(q.PurchaseStatus.SortKey).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	results := make([]query.PurchaseStatusCountResult, len(rows))
	for i, row := range rows {
		results[i] = query.PurchaseStatusCountResult{
			StatusID:   row.StatusID,
			StatusCode: int(row.StatusCode),
			StatusName: row.StatusName,
			Count:      row.PurchaseCount,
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
