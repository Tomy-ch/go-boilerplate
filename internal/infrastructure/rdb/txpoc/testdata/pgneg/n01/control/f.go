package control

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB, id uuid.UUID) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(q.Product.Quantity.Eq(1), q.Product.ID.Eq(id)).UpdateSimple(q.Product.Name.Value("x"))
}
