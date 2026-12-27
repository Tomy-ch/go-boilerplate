package bad

import (
	"context"
	"database/sql/driver"
	"fmt"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	legacy "go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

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

var columns = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	p, o := q.Product.As("p"), q.Outbox.As("o")
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(p.Price)).Find()                         // want col-type
	_, _ = p.WithContext(ctx).Where(p.CreatedAt.LtCol(q.TypeSample.OccurredOn)).Find()  // want col-type
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(p.ID)).Find()                            // want tautology
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(field.NewField("p", "price"))).Find()    // want position
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(p.CreatedAt.Date())).Find()              // want method
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(field.NewTime("p", "x").Now())).Find()   // want position
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(field.NewString("", "").Lower())).Find() // want position
	_, _ = p.WithContext(ctx).Where(p.Name.Like("a%")).Find()                           // want method
	_, _ = p.WithContext(ctx).Where(p.LockVersion.Add(1).Eq(2)).Find()                  // want position
	_, _ = p.WithContext(ctx).Where(field.Or(p.LockVersion.Eq(2))).Find()               // want position
	_, _ = p.WithContext(ctx).Where(gen.Exists(nil)).Find()                             // want position
	_, _ = p.WithContext(ctx).Order(p.Name.Lower()).Find()                              // want position
	_, _ = p.WithContext(ctx).Join(p.Table("x"), p.ID.EqCol(p.CategoryID)).Find()       // want position
	_, _ = o.WithContext(ctx).UpdateSimple(o.CreatedAt.SetCol(q.TypeSample.OccurredOn)) // want col-type
	_, _ = o.WithContext(ctx).UpdateSimple(q.Product.Name.Value("x"))                   // want table
	_, _ = o.WithContext(ctx).UpdateSimple(o.CreatedAt.Null())                          // want method
	_, _ = o.WithContext(ctx).UpdateSimple(o.Status.Zero())                             // want method
	_, _ = o.WithContext(ctx).UpdateSimple(field.NewString("", "x").Value("x"))         // want position
	_, _ = o.WithContext(ctx).UpdateSimple()                                            // want empty
}

var values = func(
	ctx context.Context,
	db *gorm.DB,
	d decimal.Decimal,
	v driver.Valuer,
	n any,
	cs []field.AssignExpr, // want position
	ids []driver.Valuer,
) {
	q := query.Use(db)
	t, p := q.TypeSample.As("t"), q.Product.As("p")
	_, _ = t.WithContext(ctx).Where(t.Uuids.Eq(v)).Find()                                    // want value-type
	_, _ = t.WithContext(ctx).Where(t.Uuids.Eq(nil)).Find()                                  // want nil
	_, _ = t.WithContext(ctx).Where(t.Uuids.In(ids...)).Find()                               // want value-type
	_, _ = t.WithContext(ctx).Where(t.Uuids.EqCol(t.Texts)).Find()                           // want col-type
	_, _ = p.WithContext(ctx).Where(p.Name.NotIn()).Find()                                   // want empty
	_, _ = p.WithContext(ctx).UpdateSimple(cs...)                                            // want position
	_, _ = p.WithContext(ctx).UpdateSimple(p.CreatedAt.SetCol(p.Name))                       // want col-type
	_, _ = p.WithContext(ctx).UpdateSimple(p.Price.Value(d), p.Name.Value(fmt.Sprint(p.ID))) // want position
	_, _ = p.WithContext(ctx).Update(p.Name, n)                                              // want method
	_ = p.WithContext(ctx).Create()                                                          // want empty
}

var flow = func(ctx context.Context, db *gorm.DB, id uuid.UUID) {
	q := query.Use(db)
	w := q.Product.WithContext(ctx).Where(q.Product.ID.Eq(id))            // want unfinished
	_, _ = w.Find()                                                       // want position
	f := q.Product.WithContext(ctx).Update                                // want position
	_, _ = f(q.Product.Name, 1)                                           // want position
	x := q.Product.Price                                                  // want position
	_, _ = q.Product.WithContext(ctx).Where(q.Product.ID.EqCol(x)).Find() // want position
	fmt.Println(q.Product.WithContext(ctx))                               // want unfinished
	q.Product.ID = q.Product.CategoryID                                   // want position position
	pp := &q.Product.Name                                                 // want position
	_ = pp                                                                // want position
	q = query.Use(db)                                                     // want position position
	var u updater = w                                                     // want position
	_, _ = u.Update(q.Product.Name, 1)                                    // want position
	_ = q.Product.WithContext(ctx).UnderlyingDB()                         // want method
	db.Exec("SELECT 1")                                                   // want gorm
	r := query.Use(db, &gen.DOConfig{})                                   // want position
	_, _ = r.Product.WithContext(ctx).Find()                              // want position
}

var conflicts = func(ctx context.Context, db *gorm.DB, row *model.Outbox, name string) {
	q := query.Use(db)
	o := q.Outbox.As("o")
	set := clause.Set{} // want position
	_ = o.WithContext(ctx).Clauses(clause.OnConflict{
		OnConstraint: "k",
		DoUpdates:    set, // want clause
	}).Create(row)
	_ = o.WithContext(ctx).Clauses(clause.OnConflict{Columns: nil, DoNothing: true}).Create(row) // want clause
	_ = o.WithContext(ctx).Clauses(clause.Locking{Strength: name}).Create(row)                   // want clause
	_ = o.WithContext(ctx).Clauses(clause.Limit{}).Create(row)                                   // want clause
}

var sameColumns = func(ctx context.Context, db *gorm.DB) {
	q, r := query.Use(db), query.Use(db)
	p, again := q.Product.As("p"), r.Product.As("p")
	named := q.Product.As("products")
	_, _ = named.WithContext(ctx).Where(named.ID.EqCol(q.Product.ID)).Find()          // want tautology
	_, _ = q.Product.WithContext(ctx).Where(q.Product.ID.EqCol(r.Product.ID)).Find()  // want tautology
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(again.ID)).Find()                      // want tautology
	_, _ = p.WithContext(ctx).Where(p.ID.EqCol(p.ID)).Find()                          // want tautology
	_, _ = p.WithContext(ctx).Where(p.LockVersion.LtCol(p.LockVersion.Add(1))).Find() // want tautology
	_, _ = p.WithContext(ctx).Where(p.CreatedAt.GtCol(p.UpdatedAt)).Find()            // want method
}

var otherTables = func(ctx context.Context, db *gorm.DB, row *model.Outbox, name string) {
	q := query.Use(db)
	old := legacy.Use(db)
	p := q.Product.As("p")
	_, _ = old.Outbox.WithContext(ctx).UpdateSimple(q.Outbox.Status.Value("x")) // want position
	twice := p.As("twice")                                                      // want position method
	_, _ = twice.WithContext(ctx).Find()                                        // want position
	named := q.Product.As(name)                                                 // want position method
	_, _ = named.WithContext(ctx).Find()                                        // want position
	_ = q.Outbox.WithContext(ctx).Clauses(clause.OnConflict{
		OnConstraint: "k",
		DoUpdates: clause.Assignments(map[string]any{
			"status":   "x",          // want value-type
			"attempts": int32(1) + 1, // want value-type
		}),
	}).Create(row)
	_ = q.Outbox.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{"attempts": q.Outbox.Attempts.Add(1)}),
		UpdateAll: true, // want clause
	}).Create(row)
}
