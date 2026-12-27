package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var columnReassigned = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	q.Outbox.Status = q.Outbox.EventType // want position position
	_, _ = q.Outbox.WithContext(ctx).Where(q.Outbox.Status.Eq("x")).Take()
}
