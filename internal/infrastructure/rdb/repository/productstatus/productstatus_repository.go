// Package productstatus は、商品ステータスリポジトリ（status.Repository）の RDB 実装を提供します。
package productstatus

import (
	"context"

	"go-boilerplate/internal/domain/product/status"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、status.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) status.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindAll は、全商品ステータスエンティティを sortKey 昇順で取得します。
func (r *repository) FindAll(ctx context.Context) (status.Statuses, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.ProductStatus.WithContext(driver.WithQueryName(ctx, "product_status.find_all")).
		Order(q.ProductStatus.SortKey.Asc()).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	productStatuses := make(status.Statuses, len(rows))
	for i, row := range rows {
		entity, err := rowToProductStatus(row.ID, row.Name, row.Code, row.SortKey)
		if err != nil {
			return nil, err
		}
		productStatuses[i] = entity
	}

	return productStatuses, nil
}

// FindByID は、ID から単一の商品ステータスエンティティを取得します。未存在は NotFound を返します。
func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*status.Status, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.ProductStatus.WithContext(driver.WithQueryName(ctx, "product_status.find_by_id")).
		Where(q.ProductStatus.ID.Eq(id)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToProductStatus(row.ID, row.Name, row.Code, row.SortKey)
}

// rowToProductStatus は、DB 行の値からドメインエンティティを再構築します。
func rowToProductStatus(id uuid.UUID, name string, code, sortKey int16) (*status.Status, error) {
	entity, err := status.New(id, status.Attributes{Name: name, Code: int(code), SortKey: int(sortKey)})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}
