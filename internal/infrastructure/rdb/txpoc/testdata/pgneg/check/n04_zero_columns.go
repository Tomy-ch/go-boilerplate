package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var zeroColumns = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.ID.Eq(1)).UpdateSimple() // want empty
}
