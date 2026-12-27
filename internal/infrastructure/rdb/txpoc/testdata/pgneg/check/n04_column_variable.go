package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var columnVariable = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	status := q.Outbox.Status                                                       // want position
	_, _ = q.Outbox.WithContext(ctx).Where(status.EqCol(q.Outbox.EventType)).Take() // want position
}
