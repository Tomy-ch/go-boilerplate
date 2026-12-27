package search

import (
	"context"
	"database/sql/driver"
	"fmt"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen/field"
	"gorm.io/gorm"
)

func orOfOne(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(q.Product.PublishedAt.IsNotNull()).
		Where(field.Or(q.Product.Quantity.Gt(0))). // want combine
		Find()
}

func orSpread(
	ctx context.Context,
	db *gorm.DB,
	exprs []field.Expr, // want position
) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(field.Or(exprs...)).Find() // want combine
}

func andEmpty(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).Where(field.Or(q.Product.Quantity.Gt(0), field.And())).Find() // want combine
}

func andOutsideOr(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.And(q.Product.Quantity.Gt(0), q.Product.PublishedAt.IsNotNull())). // want position
		Find()
}

func orColumnType(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.Or(q.Product.ID.EqCol(q.Product.Price), q.Product.Quantity.Gt(0))). // want col-type
		Find()
}

func orValueType(ctx context.Context, db *gorm.DB, v driver.Valuer) {
	q := query.Use(db)
	_, _ = q.TypeSample.WithContext(ctx).
		Where(field.Or(q.TypeSample.Uuids.Eq(v), q.TypeSample.Uuids.IsNull())). // want value-type
		Find()
}

func ilikeNumberColumn(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Quantity.RawExpr(), "%1%")). // want col-type
		Find()
}

func ilikeOtherSQL(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? LIKE ?", q.Product.Name.RawExpr(), "%a%")). // want ilike
		Find()
}

func ilikeSQLInVariable(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	sql := "? ILIKE ?"
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw(sql, q.Product.Name.RawExpr(), "%a%")). // want ilike
		Find()
}

func ilikeLoweredColumn(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.Lower().RawExpr(), "%a%")). // want position
		Find()
}

func ilikeValueType(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.RawExpr(), 1)). // want value-type
		Find()
}

func ilikeValueHidesDAO(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.Product.WithContext(ctx).
		Where(field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.RawExpr(), fmt.Sprint(q.Product.ID))). // want position
		Find()
}
