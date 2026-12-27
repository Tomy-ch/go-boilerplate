package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var daoReplaced = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	do := q.Outbox.WithContext(ctx)       // want unfinished
	do.DO = q.Product.WithContext(ctx).DO // want position position
	_, _ = do.Take()                      // want position
	_, _ = q.Outbox.WithContext(ctx).Take()
}
