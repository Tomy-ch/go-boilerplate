package bad

import (
	"context"
	"database/sql/driver"

	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/model"
	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/query"
	legacy "go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/query"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type updater interface {
	Update(field.Expr, any) (gen.ResultInfo, error) // want position
}

type wrapped = gen.DO // want position

var shared = query.Use(nil) // want position

var columns = func(ctx context.Context, db *gorm.DB, v driver.Valuer) {
	q := query.Use(db)
	p, o, t := q.Product.As("p"), q.Outbox.As("o"), q.TypeSample.As("t")
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(p.Price)).Find()                       // want col-type
	_, _ = p.WithContext(ctx).Where(p.CreatedAt.LtCol(t.OccurredOn)).Find()           // want col-type
	_, _ = o.WithContext(ctx).UpdateSimple(o.CreatedAt.SetCol(t.OccurredOn))          // want col-type
	_, _ = p.WithContext(ctx).Where(p.LockVersion.EqCol(p.LockVersion.Add(0))).Find() // want tautology
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(field.NewTime("p", "x").Now())).Find() // want position
	_, _ = p.WithContext(ctx).Where(p.Name.Like("a%")).Find()                         // want method
	_, _ = t.WithContext(ctx).Where(t.Uuids.Eq(v)).Find()                             // want value-type
	_, _ = t.WithContext(ctx).Where(t.Uuids.Eq(nil)).Find()                           // want nil
	_, _ = o.WithContext(ctx).UpdateSimple(q.Product.Name.Value("x"))                 // want table
	_, _ = o.WithContext(ctx).UpdateSimple()                                          // want empty
}

var old = func(ctx context.Context, db *gorm.DB) {
	_, _ = legacy.Use(db).Outbox.WithContext(ctx).UpdateSimple(query.Use(db).Outbox.Status.Value("x")) // want position position
}

var flow = func(ctx context.Context, db *gorm.DB, row *model.Outbox) {
	q := query.Use(db)
	q.Product.ID = q.Product.CategoryID                               // want position position
	w := q.Product.WithContext(ctx)                                   // want unfinished
	_, _ = w.Find()                                                   // want position
	db.Exec("SELECT 1")                                               // want gorm
	_ = q.Outbox.WithContext(ctx).Clauses(clause.Limit{}).Create(row) // want clause
	_ = q.Outbox.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "price"}}, DoNothing: true, // want column
	}).Create(row)
}
