package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var updateAny = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.ID.Eq(1)).Update(q.Outbox.Attempts, "x") // want method
	_, _ = q.Outbox.WithContext(ctx).Take()
}
