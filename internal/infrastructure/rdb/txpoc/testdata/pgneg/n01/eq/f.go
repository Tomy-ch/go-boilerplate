package eq

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(q.Product.Quantity.Eq("x")). // want type-mismatch:31 "(untyped string constant) as int32 value in argument to q.Product.Quantity.Eq"
		Take()
}
