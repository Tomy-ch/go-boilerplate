package useridentity

import (
	"context"
	"slices"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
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

	q := query.Use(driver.Gorm(ctx, f.db))
	rows, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user_identity.find_subjects")).
		Select(q.UserIdentity.Subject).
		Where(q.UserIdentity.UserID.Eq(userID)).
		Order(q.UserIdentity.Subject).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	subjects := make([]string, len(rows))
	for i, row := range rows {
		subjects[i] = row.Subject
	}
	return slices.Compact(subjects), nil
}
