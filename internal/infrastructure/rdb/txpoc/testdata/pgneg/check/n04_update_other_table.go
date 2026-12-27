package check

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var updateOtherTable = func(ctx context.Context, db *gorm.DB, at time.Time) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).UpdateSimple(q.Product.CreatedAt.Value(at)) // want table
}
