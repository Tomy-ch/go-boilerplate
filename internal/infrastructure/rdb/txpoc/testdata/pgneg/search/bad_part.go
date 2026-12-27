package search

import (
	"context"
	"fmt"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

func functionInitialValue(q *query.Query) []gen.Condition {
	out := []gen.Condition{q.Product.Quantity.Gt(0)} // want part
	return out
}

func functionShadowedVariable(q *query.Query, on bool) []gen.Condition {
	var out []gen.Condition
	if on {
		var out []gen.Condition                     // want part
		out = append(out, q.Product.Quantity.Gt(0)) // want part
	}
	return out
}

func functionExtraStatement(q *query.Query, on bool) []gen.Condition {
	var out []gen.Condition
	fmt.Println(on) // want part
	out = append(out, q.Product.Quantity.Gt(0))
	return out
}

func functionSpreadAppend(q *query.Query) []gen.Condition {
	var out []gen.Condition
	out = append(out, out...) // want part
	return out
}

func functionTakesDAOValue(
	q *query.Query,
	quantity field.Int32, // want part
) []gen.Condition {
	var out []gen.Condition
	out = append(out, q.Product.Quantity.Gt(0))
	out = append(out, quantity.Gt(0)) // want position
	return out
}

func functionColumnType(q *query.Query) []gen.Condition {
	var out []gen.Condition
	out = append(out, q.Product.ID.EqCol(q.Product.Price)) // want col-type
	return out
}

func stocked(q *query.Query) []gen.Condition {
	var out []gen.Condition
	out = append(out, q.Product.Quantity.Gt(0))
	return out
}

func functionKeptAsValue(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	f := stocked                                            // want position
	_, _ = q.Product.WithContext(ctx).Where(f(q)...).Find() // want position
}

func functionCalledElsewhere(db *gorm.DB) {
	q := query.Use(db)
	_ = stocked(q) // want position
}

func functionInDelete(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(stocked(q)...).Delete() // want part
}

func functionInUpdate(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(stocked(q)...).UpdateSimple(q.Product.Name.Value("x")) // want part
}
