package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var onConflictForm = func(ctx context.Context, db *gorm.DB, row *model.Outbox) {
	q := query.Use(db)
	_ = q.Outbox.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(row) // want clause
}
