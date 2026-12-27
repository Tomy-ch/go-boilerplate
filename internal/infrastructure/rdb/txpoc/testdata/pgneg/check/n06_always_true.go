package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var n06AlwaysTrue = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.ID.IsNotNull()).Delete()
}
