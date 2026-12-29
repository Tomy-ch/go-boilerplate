package outside

import (
	"context"

	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/model"
	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/query"

	"gorm.io/gorm"
)

var count = func(ctx context.Context, db *gorm.DB) (*model.Outbox, error) {
	q := query.Use(db)
	return q.Outbox.WithContext(ctx).Take()
}
