package outside

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var count = func(ctx context.Context, db *gorm.DB) (*model.Outbox, error) {
	q := query.Use(db)
	return q.Outbox.WithContext(ctx).Take()
}
