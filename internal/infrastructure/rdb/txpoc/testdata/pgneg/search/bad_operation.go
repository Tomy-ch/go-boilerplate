package search

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gorm"
)

func run(any) {}

func chainKeptInVariable(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	do := q.Product.WithContext(ctx).Where(q.Product.Quantity.Gt(0)) // want unfinished
	_, _ = do.Find()                                                 // want position
}

func chainOverwrittenInOneBranch(ctx context.Context, db *gorm.DB, reset bool) {
	q := query.Use(db)
	do := q.Product.WithContext(ctx).Where(q.Product.PublishedAt.IsNotNull()) // want unfinished
	if reset {
		do = q.Product.WithContext(ctx) // want position unfinished
	}
	_, _ = do.Find() // want position
}

func chainPassedToFunction(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	run(q.Product.WithContext(ctx)) // want unfinished
}

func aliasInSearch(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	p := q.Product.As("p")           // want position method
	_, _ = p.WithContext(ctx).Find() // want position
}

func existsInSearch(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(gen.Exists(q.ProductCategory.WithContext(ctx).Where(q.ProductCategory.ID.EqCol(q.Product.CategoryID)))). // want position
		Find()
}

func notInSearch(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Not(q.Product.Quantity.Gt(0)).Find() // want method
}

func countAfterLimit(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Limit(0).Count() // want count
}

func countAfterOrder(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Order(q.Product.ID).Count() // want count
}
