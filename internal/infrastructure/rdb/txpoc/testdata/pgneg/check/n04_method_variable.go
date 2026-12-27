package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var methodVariable = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	eq := q.Outbox.Status.Eq                               // want position
	_, _ = q.Outbox.WithContext(ctx).Where(eq("x")).Take() // want position
}
