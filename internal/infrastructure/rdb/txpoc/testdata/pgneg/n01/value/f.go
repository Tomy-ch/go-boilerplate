package value

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		UpdateSimple(q.Product.Name.Value(1)) // want type-mismatch:37 "(untyped int constant) as string value in argument to q.Product.Name.Value"
}
