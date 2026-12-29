// Package ranking は、商品売上ランキングのクエリサービス実装を提供します。
package ranking

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/ranking/query"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
)

type service struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

type quantityRow struct {
	ProductID    uuid.UUID       `gorm:"column:product_id"`
	Name         string          `gorm:"column:name"`
	Price        decimal.Decimal `gorm:"column:price"`
	PublishedAt  *time.Time      `gorm:"column:published_at"`
	SoldQuantity int64           `gorm:"column:sold_quantity"`
}

type amountRow struct {
	ProductID   uuid.UUID       `gorm:"column:product_id"`
	Name        string          `gorm:"column:name"`
	Price       decimal.Decimal `gorm:"column:price"`
	PublishedAt *time.Time      `gorm:"column:published_at"`
	SalesAmount decimal.Decimal `gorm:"column:sales_amount"`
}

// New は、商品売上ランキングのクエリサービス実装を生成して返します。
func New(db driver.DatabaseDriver, tf observability.TracerFactory) query.ProductRankingQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

// ListQuantityRanking は、購入明細を集計した販売数量ランキングを降順で返します。
func (s *service) ListQuantityRanking(
	ctx context.Context, params query.RankingQueryParams,
) ([]query.QuantityRankingResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	limitCount, err := safecast.IntToInt32(params.Limit)
	if err != nil {
		return nil, xerrors.Wrap(err, "invalid ranking limit")
	}

	if err = checkLimit(ctx, limitCount); err != nil {
		return nil, err
	}

	var rows []quantityRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err = q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "product_ranking.list_quantity")).
		Select(
			q.Product.ID.As("product_id"), q.Product.Name, q.Product.Price, q.Product.PublishedAt,
			q.PurchaseDetail.Quantity.Sum().As("sold_quantity"),
		).
		Join(q.Purchase, q.PurchaseDetail.PurchaseID.EqCol(q.Purchase.ID), q.Purchase.CanceledAt.IsNull()).
		Join(q.Product, q.PurchaseDetail.ProductID.EqCol(q.Product.ID), q.Product.PublishedAt.IsNotNull()).
		Where(orderedWithin(q, params.Window.After(), params.Window.Before())...).
		Group(q.Product.ID).
		Order(q.PurchaseDetail.Quantity.Sum().Desc(), q.Product.ID).
		Limit(int(limitCount)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	results := make([]query.QuantityRankingResult, len(rows))
	for i, row := range rows {
		results[i] = query.QuantityRankingResult{
			ProductID:    row.ProductID,
			Name:         row.Name,
			Price:        row.Price,
			PublishedAt:  row.PublishedAt,
			SoldQuantity: row.SoldQuantity,
		}
	}
	return results, nil
}

// ListAmountRanking は、購入明細を集計した売上金額ランキングを降順で返します。
func (s *service) ListAmountRanking(
	ctx context.Context, params query.RankingQueryParams,
) ([]query.AmountRankingResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	limitCount, err := safecast.IntToInt32(params.Limit)
	if err != nil {
		return nil, xerrors.Wrap(err, "invalid ranking limit")
	}

	if err = checkLimit(ctx, limitCount); err != nil {
		return nil, err
	}

	var rows []amountRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err = q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "product_ranking.list_amount")).
		Select(
			q.Product.ID.As("product_id"), q.Product.Name, q.Product.Price, q.Product.PublishedAt,
			daoexpr.SumProduct(q.PurchaseDetail.UnitPrice, q.PurchaseDetail.Quantity).As("sales_amount"),
		).
		Join(q.Purchase, q.PurchaseDetail.PurchaseID.EqCol(q.Purchase.ID), q.Purchase.CanceledAt.IsNull()).
		Join(q.Product, q.PurchaseDetail.ProductID.EqCol(q.Product.ID), q.Product.PublishedAt.IsNotNull()).
		Where(orderedWithin(q, params.Window.After(), params.Window.Before())...).
		Group(q.Product.ID).
		Order(daoexpr.SumProduct(q.PurchaseDetail.UnitPrice, q.PurchaseDetail.Quantity).Desc(), q.Product.ID).
		Limit(int(limitCount)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	results := make([]query.AmountRankingResult, len(rows))
	for i, row := range rows {
		results[i] = query.AmountRankingResult{
			ProductID:   row.ProductID,
			Name:        row.Name,
			Price:       row.Price,
			PublishedAt: row.PublishedAt,
			SalesAmount: row.SalesAmount,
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

// checkLimit は、負の件数を断ります。GORM は、負の件数では LIMIT を書かないため、件数の上限が外れます。
func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}
