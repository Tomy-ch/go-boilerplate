package implicit

import (
	"context"

	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/query"

	"gorm.io/gorm"
)

var take = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Take()
}

var source = func(db *gorm.DB) *query.Query { return query.Use(db) }
