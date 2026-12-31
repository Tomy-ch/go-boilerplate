// Package product は、商品画像クエリサービス（query.ProductImageQueryService）の RDB 実装を提供します。
package product

import (
	"context"
	"slices"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	productquery "go-boilerplate/internal/usecase/product/query"
)

type service struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、商品画像クエリサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) productquery.ProductImageQueryService {
	return &service{
		db:     db,
		tracer: tf.Infra(),
	}
}

func (s *service) FilterExistingImagePaths(ctx context.Context, paths []string) ([]string, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if len(paths) == 0 {
		return nil, nil
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	var rows []struct {
		ImagePath string `gorm:"column:image_path"`
	}
	err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product_image.filter_existing_paths")).
		Select(q.ProductImage.ImagePath).
		Where(q.ProductImage.ImagePath.In(paths...), q.ProductImage.DeletedAt.IsNull()).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, nil
	}

	existing := make([]string, len(rows))
	for i, row := range rows {
		existing[i] = row.ImagePath
	}
	slices.Sort(existing)

	return slices.Compact(existing), nil
}
