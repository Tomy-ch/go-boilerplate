// Package good は、製品のコードとして許す書き方の見本です。
package good

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"gorm.io/gorm"
)

type joinedRow struct {
	model.Outbox
	Last int64 `gorm:"column:last"`
}

var search = func(ctx context.Context, db *gorm.DB, excluded []string) ([]joinedRow, int64, error) {
	q := query.Use(db)
	var rows []joinedRow
	if err := q.Outbox.WithContext(driver.WithQueryName(ctx, "good.search")).
		Select(q.Outbox.ALL, q.RealtimeStreamSequence.LastSequence.As("last")).
		Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey)).
		Where(conditions(q, excluded)...).Scan(&rows); err != nil {
		return nil, 0, err
	}
	count, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "good.count")).Where(conditions(q, excluded)...).Count()
	return rows, count, err
}
