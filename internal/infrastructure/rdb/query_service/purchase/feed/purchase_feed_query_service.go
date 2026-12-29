// Package feed は、購入履歴一覧クエリサービス（query.PurchaseFeedQueryService）の RDB 実装を提供します。
package feed

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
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

	return s.find(ctx, &userID, params)
}

// FindFeedAll は、所有者の条件を持たない点だけが FindFeedByUserID と異なります。
// 可視範囲の認可は呼び出し側の責務です（docs/spec/usecase/purchase.md 参照）。
func (s *service) FindFeedAll(
	ctx context.Context, params query.ListFeedParams,
) ([]query.PurchaseFeedReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	return s.find(ctx, nil, params)
}

// find の件数の上限は、明細を結合する外側でなく、購入を選ぶ副問い合わせに掛けます。外側に掛けると、
// 明細の無い購入を除いた分を、次の購入で補ってしまいます。
func (s *service) find(ctx context.Context, userID *uuid.UUID, params query.ListFeedParams) ([]query.PurchaseFeedReadModel, error) {
	if err := checkLimit(ctx, params.Limit); err != nil {
		return nil, err
	}

	var rows []feedRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	p, d := q.Purchase.As("p"), q.PurchaseDetail.As("d")
	ps, first, item := q.PurchaseStatus.As("ps"), q.PurchaseDetail.As("first"), q.PurchaseDetail.As("item")
	err := p.WithContext(driver.WithQueryName(ctx, "purchase_feed.find")).
		Clauses(daoexpr.JoinLateral(d.WithContext(ctx).Select(d.ALL).Where(d.PurchaseID.EqCol(p.ID)).Order(d.ID).Limit(1), first)).
		Select(
			p.ID, p.Code, p.TotalAmount, p.OrderedAt,
			ps.ID.As("status_id"), ps.Code.As("status_code"), ps.Name.As("status_name"),
			q.Product.Name.As("first_item_name"), item.ID.Count().As("item_count"),
		).
		Join(ps, p.StatusID.EqCol(ps.ID)).
		Join(q.Product, first.ProductID.EqCol(q.Product.ID)).
		Join(item, item.PurchaseID.EqCol(p.ID)).
		Where(p.Columns(p.ID).In(q.Purchase.WithContext(ctx).
			Select(q.Purchase.ID).
			Where(selected(q, ctx, userID, params.StatusCodes, params.ProductID)...).
			Where(orderedWithin(q, params.Window.After(), params.Window.Before())...).
			Where(after(q, params.AfterOrderedAt, params.AfterID)...).
			Order(q.Purchase.OrderedAt.Desc(), q.Purchase.ID.Desc()).
			Limit(int(params.Limit)))).
		Group(p.ID, ps.ID, q.Product.ID).
		Order(p.OrderedAt.Desc(), p.ID.Desc()).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return toFeedReadModels(rows), nil
}

func selected(q *daoquery.Query, ctx context.Context, userID *uuid.UUID, statusCodes []int16, productID *uuid.UUID) []gen.Condition {
	var out []gen.Condition
	if userID != nil {
		out = append(out, q.Purchase.UserID.Eq(*userID))
	}
	if len(statusCodes) > 0 {
		out = append(out, gen.Exists(q.PurchaseStatus.WithContext(ctx).
			Where(q.PurchaseStatus.ID.EqCol(q.Purchase.StatusID), daoexpr.EqAny(q.PurchaseStatus.Code, statusCodes))))
	}
	if productID != nil {
		out = append(out, gen.Exists(q.PurchaseDetail.WithContext(ctx).
			Where(q.PurchaseDetail.PurchaseID.EqCol(q.Purchase.ID), q.PurchaseDetail.ProductID.Eq(*productID))))
	}
	return out
}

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

func after(q *daoquery.Query, orderedAt *time.Time, id *uuid.UUID) []gen.Condition {
	var out []gen.Condition
	if orderedAt != nil && id != nil {
		out = append(out, field.Or(q.Purchase.OrderedAt.Lt(*orderedAt), field.And(q.Purchase.OrderedAt.Eq(*orderedAt), q.Purchase.ID.Lt(*id))))
	}
	return out
}

// checkLimit は、負の件数を DAO に渡す前に断ります。GORM は、負の件数では LIMIT を書きません。
func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}

func toFeedReadModels(rows []feedRow) []query.PurchaseFeedReadModel {
	items := make([]query.PurchaseFeedReadModel, len(rows))
	for i, row := range rows {
		items[i] = toFeedReadModel(row)
	}
	return items
}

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
