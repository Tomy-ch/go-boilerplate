// Package dashboard は、admin ダッシュボード横断集計クエリサービス（query.DashboardQueryService）の RDB 実装を提供します。
package dashboard

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/dashboard/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/uuid"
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
// キャンセル済みの購入は WHERE 述語（canceled_at IS NULL）で除外し、未払いの購入は含めます。
func (s *service) SummarizeSales(ctx context.Context, window timewindow.Window) (query.SalesResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var row salesRow
	err := driver.Gorm(driver.WithQueryName(ctx, "dashboard.summarize_sales"), s.db).
		Raw(summarizeSalesSQL, window.After(), window.Before()).
		Take(&row).Error
	if err != nil {
		return query.SalesResult{}, pgerror.NormalizeError(err)
	}

	return query.SalesResult{Amount: row.SalesAmount, Count: row.SalesCount}, nil
}

// CountPurchasesByStatus は、指定期間に注文された購入のステータス別件数を返します。
// ステータス名は purchase_statuses との一意な等結合で解決します。
func (s *service) CountPurchasesByStatus(
	ctx context.Context, window timewindow.Window,
) ([]query.PurchaseStatusCountResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []purchaseStatusCountRow
	err := driver.Gorm(driver.WithQueryName(ctx, "dashboard.count_purchases_by_status"), s.db).
		Raw(countPurchasesByStatusSQL, window.After(), window.Before()).
		Scan(&rows).Error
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
