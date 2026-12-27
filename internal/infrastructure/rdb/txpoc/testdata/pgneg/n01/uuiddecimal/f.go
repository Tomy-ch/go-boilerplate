package uuiddecimal

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/pkg/decimal"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB, price decimal.Decimal) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(q.Product.ID.Eq(price)). // want type-mismatch:25 "Decimal) as "go-boilerplate/pkg/uuid".UUID value in argument to q.Product.ID.Eq"
		Take()
}
