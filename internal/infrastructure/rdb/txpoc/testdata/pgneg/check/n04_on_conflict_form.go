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
	_ = q.Outbox.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{"attempts": q.Outbox.Attempts.Add(1)}),
		UpdateAll: true, // want clause
	}).Create(row)
}
