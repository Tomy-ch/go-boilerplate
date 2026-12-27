package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

type taker interface{ Take() (*model.Outbox, error) }

var interfaceCall = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	var t taker = q.Outbox.WithContext(ctx) // want unfinished
	_, _ = t.Take()
	_, _ = q.Outbox.WithContext(ctx).Take()
}
