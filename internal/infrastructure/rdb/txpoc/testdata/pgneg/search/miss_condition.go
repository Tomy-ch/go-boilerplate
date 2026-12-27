package search

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gorm"
)

func conditionOmittedInOneBranch(q *query.Query, low, high *int32) []gen.Condition {
	var out []gen.Condition
	if low != nil {
		out = append(out, q.Product.Quantity.Gte(*low))
	} else if high != nil {
		out = append(out, q.Product.Quantity.Lte(*high))
	}
	return out
}

func omitted(ctx context.Context, db *gorm.DB, low, high *int32) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(conditionOmittedInOneBranch(q, low, high)...).Find()
}
