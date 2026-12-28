// Package feed は、購入履歴一覧クエリサービス（query.PurchaseFeedQueryService）の RDB 実装を提供します。
package feed

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/pkg/uuid"
)

type (
	service struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	feedRow struct {
		ID            uuid.UUID `gorm:"column:id"`
		Code          string    `gorm:"column:code"`
		TotalAmount   int64     `gorm:"column:total_amount"`
		OrderedAt     time.Time `gorm:"column:ordered_at"`
		StatusID      uuid.UUID `gorm:"column:status_id"`
		StatusCode    int16     `gorm:"column:status_code"`
		StatusName    string    `gorm:"column:status_name"`
		FirstItemName string    `gorm:"column:first_item_name"`
		ItemCount     int64     `gorm:"column:item_count"`
	}
)

// New は、購入履歴一覧クエリサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.PurchaseFeedQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindFeedByUserID は、(ordered_at DESC, id DESC) の keyset で取得し、ステータスと明細の要約を
// 結合で解決します。
func (s *service) FindFeedByUserID(
	ctx context.Context, userID uuid.UUID, params query.ListFeedParams,
) ([]query.PurchaseFeedReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []feedRow
	if params.AfterOrderedAt == nil || params.AfterID == nil {
		err := driver.Gorm(driver.WithQueryName(ctx, "purchase_feed.find_first_by_user_id"), s.db).
			Raw(findFirstByUserIDSQL, userID, params.Window.After(), params.Window.Before(), params.StatusCodes, params.ProductID, params.Limit).
			Scan(&rows).Error
		if err != nil {
			return nil, pgerror.NormalizeError(err)
		}
		return toFeedReadModels(rows), nil
	}

	err := driver.Gorm(driver.WithQueryName(ctx, "purchase_feed.find_after_by_user_id"), s.db).
		Raw(
			findAfterByUserIDSQL,
			userID, *params.AfterOrderedAt, *params.AfterID,
			params.Window.After(), params.Window.Before(), params.StatusCodes, params.ProductID, params.Limit,
		).
		Scan(&rows).Error
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return toFeedReadModels(rows), nil
}

// FindFeedAll は、所有者の条件を持たない点だけが FindFeedByUserID と異なります。
// 可視範囲の認可は呼び出し側の責務です（docs/spec/usecase/purchase.md 参照）。
func (s *service) FindFeedAll(
	ctx context.Context, params query.ListFeedParams,
) ([]query.PurchaseFeedReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var rows []feedRow
	if params.AfterOrderedAt == nil || params.AfterID == nil {
		err := driver.Gorm(driver.WithQueryName(ctx, "purchase_feed.find_first_all"), s.db).
			Raw(findFirstAllSQL, params.Window.After(), params.Window.Before(), params.StatusCodes, params.ProductID, params.Limit).
			Scan(&rows).Error
		if err != nil {
			return nil, pgerror.NormalizeError(err)
		}
		return toFeedReadModels(rows), nil
	}

	err := driver.Gorm(driver.WithQueryName(ctx, "purchase_feed.find_after_all"), s.db).
		Raw(
			findAfterAllSQL,
			*params.AfterOrderedAt, *params.AfterID,
			params.Window.After(), params.Window.Before(), params.StatusCodes, params.ProductID, params.Limit,
		).
		Scan(&rows).Error
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return toFeedReadModels(rows), nil
}

func toFeedReadModels(rows []feedRow) []query.PurchaseFeedReadModel {
	items := make([]query.PurchaseFeedReadModel, len(rows))
	for i, row := range rows {
		items[i] = toFeedReadModel(row)
	}
	return items
}

// toFeedReadModel は、合計金額と明細の行数を決済スケール / BIGINT から int へ狭め、
// ステータスと明細の要約には結合先の値を詰めます。
func toFeedReadModel(row feedRow) query.PurchaseFeedReadModel {
	return query.PurchaseFeedReadModel{
		Code:          row.Code,
		TotalAmount:   int(row.TotalAmount),
		StatusID:      row.StatusID,
		StatusCode:    int(row.StatusCode),
		StatusName:    row.StatusName,
		FirstItemName: row.FirstItemName,
		ItemCount:     int(row.ItemCount),
		OrderedAt:     row.OrderedAt,
		ID:            row.ID,
	}
}
