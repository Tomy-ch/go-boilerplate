package good

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen"
	"gorm.io/gorm"
)

var assigned = func(ctx context.Context, db *gorm.DB, id uuid.UUID, now time.Time) (int64, error) {
	q := query.Use(db)
	row := &model.Outbox{MessageID: id, Headers: "{}", Status: "", Attempts: 0, CreatedAt: now, NextAttemptAt: now}
	err := q.Outbox.WithContext(driver.WithQueryName(ctx, "good.assigned")).Create(row)
	return row.ID, err
}

var omitted = func(ctx context.Context, db *gorm.DB, rows []*model.Outbox) error {
	q := query.Use(db)
	return q.Outbox.WithContext(driver.WithQueryName(ctx, "good.omitted")).
		Omit(q.Outbox.MessageID, q.Outbox.Headers, q.Outbox.Status, q.Outbox.Attempts, q.Outbox.CreatedAt, q.Outbox.NextAttemptAt).
		Create(rows...)
}

var claimed = func(ctx context.Context, db *gorm.DB, keep []int64) error {
	q := query.Use(db)
	o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
	if n := 1; n > 0 && len(keep) > 0 {
		_, err := o.WithContext(driver.WithQueryName(ctx, "good.claimed")).
			Where(o.ID.NotIn(keep...)).
			Not(gen.Exists(earlier.WithContext(ctx).Select(earlier.ID).Where(earlier.OrderingKey.EqCol(o.OrderingKey)))).
			Find()
		return err
	}
	return nil
}
