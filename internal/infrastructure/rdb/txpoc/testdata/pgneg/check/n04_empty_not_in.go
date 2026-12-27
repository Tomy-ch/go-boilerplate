package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var emptyNotIn = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.ID.NotIn()).Take() // want empty
}
