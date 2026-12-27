package search

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

func conditionFunction(q *query.Query, low, high *int32, codes []int16) []gen.Condition {
	var out []gen.Condition
	if low != nil {
		out = append(out, q.Product.Quantity.Gte(*low))
	}
	if high != nil {
		out = append(out, q.Product.Quantity.Lte(*high))
	} else {
		out = append(out, q.Product.PublishedAt.IsNotNull(), q.Product.DiscontinuedAt.IsNull())
	}
	if len(codes) > 0 {
		out = append(out, q.ProductCategory.Code.In(codes...))
	}
	return out
}

func orderFunction(q *query.Query, ascending bool) []field.Expr {
	var out []field.Expr
	if ascending {
		out = append(out, q.Product.CreatedAt, q.Product.ID)
	} else {
		out = append(out, q.Product.CreatedAt.Desc(), q.Product.ID.Desc())
	}
	return out
}

func joinThenCondition(ctx context.Context, db *gorm.DB, low, high *int32, codes []int16) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(conditionFunction(q, low, high, codes)...).
		Order(orderFunction(q, low == nil)...).
		Limit(1).
		Find()
}

func count(ctx context.Context, db *gorm.DB, low, high *int32, codes []int16) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(conditionFunction(q, low, high, codes)...).
		Count()
}

func orOfTwo(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(field.Or(q.Product.Quantity.Eq(0), q.Product.PublishedAt.IsNull())).Find()
}

func andInsideOr(ctx context.Context, db *gorm.DB, at time.Time) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.Or(
			q.Product.CreatedAt.Gt(at),
			field.And(q.Product.CreatedAt.Eq(at), q.Product.Quantity.Gt(0)),
		)).
		Find()
}

func ilikeText(ctx context.Context, db *gorm.DB, word string) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Description.RawExpr(), "%"+word+"%")).
		Find()
}

func ilikeVarchar(ctx context.Context, db *gorm.DB, word string) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.RawExpr(), "%"+word+"%")).
		Find()
}
