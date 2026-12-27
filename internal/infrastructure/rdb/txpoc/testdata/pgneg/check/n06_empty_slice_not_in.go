package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var n06EmptySliceNotIn = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	ids := []int64{}
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.ID.NotIn(ids...)).Delete()
}
