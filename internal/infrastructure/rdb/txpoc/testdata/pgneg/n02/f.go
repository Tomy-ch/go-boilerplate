package n02

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(q.Product.Description.Eq("x")).Take() // want undefined:52 "q.Product.Description undefined"
}
