package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

var filter = func(c field.String) gen.Condition { return c.Eq("x") } // want position position position

var helperFunction = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Outbox.WithContext(ctx).Where(filter(q.Outbox.Status)).Take() // want position
}
