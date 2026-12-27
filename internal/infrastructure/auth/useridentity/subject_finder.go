package useridentity

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/sqlc/gen"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/uuid"
)

type subjectFinder struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// NewSubjectFinder は、authbd.SubjectFinder の RDB 実装を生成して返します。
func NewSubjectFinder(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) authbd.SubjectFinder {
	return &subjectFinder{
		db:     db,
		tracer: tf.Infra(),
	}
}

func (f *subjectFinder) FindSubjectsByUserID(ctx context.Context, userID uuid.UUID) ([]string, error) {
	ctx, endSpan := f.tracer.Start(ctx)
	defer endSpan()

	db := gen.New(driver.New(ctx, f.db))
	subjects, err := db.FindSubjectsByUserID(ctx, userID)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return subjects, nil
}
