// Package bad は、製品のコードで違反になる書き方の見本です。
package bad

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"gorm.io/gorm"
)

type handmade struct {
	gorm.Model // want model
}

type joinedRow struct {
	model.Outbox
	Last string `gorm:"column:last"`
}

const lockSQL = "SELECT pg_advisory_xact_lock($1)"

var each = func(ctx context.Context, d driver.DatabaseDriver, db *gorm.DB, rows []*model.Outbox, ids []int64) {
	q := query.Use(db)
	o, s := q.Outbox.As("o"), q.RealtimeStreamSequence.As("s")
	var joined []joinedRow
	_, _ = o.WithContext(ctx).Find() // want query-name
	_ = o.WithContext(driver.WithQueryName(ctx, "bad")).
		Create(&model.Outbox{Status: "pending"}) // want default
	_ = o.WithContext(driver.WithQueryName(ctx, "bad")).Omit(o.Status).
		Create(rows...) // want default
	_ = s.WithContext(driver.WithQueryName(ctx, "bad")).
		Omit(o.Status). // want table
		Create(&model.RealtimeStreamSequence{StreamID: "a"})
	_, _ = o.WithContext(driver.WithQueryName(ctx, "bad")).
		Where(o.ID.NotIn(ids...)).Find() // want not-in
	_ = o.WithContext(driver.WithQueryName(ctx, "bad")).
		Join(s, s.StreamID.EqCol(o.OrderingKey)).
		Select(o.ALL, s.LastSequence.As("last")).
		Scan(&joined) // want scan
	_, _ = o.WithContext(driver.WithQueryName(ctx, "bad")).
		Join(s).Select(o.ID).Find() // want empty
	_ = q.Transaction(nil)                                // want position method
	_ = q.Begin()                                         // want position method
	_ = db.Begin()                                        // want gorm
	_ = driver.Gorm(driver.WithQueryName(ctx, "bad"), d). // want ledger
								Exec(lockSQL, "a").Error
	_ = driver.Gorm(driver.WithQueryName(ctx, "bad"), d).Exec("SELECT 1").Error // want fixed-sql
	_ = driver.Gorm(ctx, d).Exec(lockSQL, 1).Error                              // want query-name
	_ = driver.Gorm(ctx, d).Raw(lockSQL, 1).Row()                               // want gorm
}
