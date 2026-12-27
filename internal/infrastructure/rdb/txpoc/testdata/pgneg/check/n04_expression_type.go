package check

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gen/field"
	"gorm.io/gorm"
)

var expressionType = func(ctx context.Context, db *gorm.DB) {
	q := query.Use(db)
	_, _ = q.TypeSample.WithContext(ctx).UpdateSimple(q.TypeSample.OccurredOn.SetCol(field.NewTime("", "").Now())) // want col-type
}
