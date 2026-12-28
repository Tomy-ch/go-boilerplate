// Package prefecture は、都道府県リポジトリ（prefecture.Repository）の RDB 実装を提供します。
package prefecture

import (
	"context"

	"go-boilerplate/internal/domain/prefecture"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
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

// New は、prefecture.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) prefecture.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindByID は、IDから都道府県エンティティを取得します。
func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*prefecture.Prefecture, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.find_by_id")).
		Select(q.Prefecture.ID, q.Prefecture.Name, q.Prefecture.Code).
		Where(q.Prefecture.ID.Eq(id)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToPrefecture(row.ID, row.Name, row.Code)
}

// FindByIDs は、複数IDから都道府県エンティティ一覧を取得します。
func (r *repository) FindByIDs(ctx context.Context, ids []uuid.UUID) (prefecture.Prefectures, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.find_by_ids")).
		Select(q.Prefecture.ID, q.Prefecture.Name, q.Prefecture.Code).
		Where(q.Prefecture.ID.In(ids...)).
		Order(q.Prefecture.SortKey).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToPrefectures(rows)
}

// FindByName は、都道府県名から都道府県エンティティを取得します。
func (r *repository) FindByName(ctx context.Context, name string) (*prefecture.Prefecture, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.find_by_name")).
		Select(q.Prefecture.ID, q.Prefecture.Name, q.Prefecture.Code).
		Where(q.Prefecture.Name.Eq(name)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToPrefecture(row.ID, row.Name, row.Code)
}

// FindAll は、全都道府県エンティティをマスタの表示順で取得します。
func (r *repository) FindAll(ctx context.Context) (prefecture.Prefectures, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.find_all")).
		Select(q.Prefecture.ID, q.Prefecture.Name, q.Prefecture.Code).
		Order(q.Prefecture.SortKey).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToPrefectures(rows)
}

func rowsToPrefectures(rows []*model.Prefecture) (prefecture.Prefectures, error) {
	prefectures := make(prefecture.Prefectures, len(rows))
	for i, row := range rows {
		prefectureEntity, err := rowToPrefecture(row.ID, row.Name, row.Code)
		if err != nil {
			return nil, err
		}
		prefectures[i] = prefectureEntity
	}

	return prefectures, nil
}

// rowToPrefecture は、DB 行の値からドメインエンティティを再構築します。
func rowToPrefecture(id uuid.UUID, name string, code int16) (*prefecture.Prefecture, error) {
	entity, err := prefecture.New(id, name, int(code))
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}
