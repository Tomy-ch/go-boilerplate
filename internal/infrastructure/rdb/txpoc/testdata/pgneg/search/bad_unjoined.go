package search

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen"
	"gorm.io/gorm"
)

func inCategory(q *query.Query, code int16) []gen.Condition {
	var out []gen.Condition
	out = append(out, q.ProductCategory.Code.Eq(code))
	return out
}

func functionUnjoinedTable(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(inCategory(q, 1)...).Find() // want unjoined
}

func unjoinedTableRightSide(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(q.Product.StatusID.EqCol(q.ProductStatus.ID)).Find() // want unjoined
}

func unjoinedTableInOrder(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Order(q.ProductStatus.SortKey.Desc()).Find() // want unjoined
}

func unjoinedTableInJoin(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Join(q.ProductCategory, q.Product.StatusID.EqCol(q.ProductStatus.ID)). // want unjoined
		Count()
}
