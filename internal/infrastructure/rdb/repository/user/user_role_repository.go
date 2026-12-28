package user

import (
	"context"

	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
)

type roleRepository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// NewRoleRepository は、user.RoleRepository の RDB 実装を生成して返します。
func NewRoleRepository(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) user.RoleRepository {
	return &roleRepository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindRolesByUserID は、指定ユーザーに割り当てられた全ロールを、マスタの表示順で取得します。
func (r *roleRepository) FindRolesByUserID(ctx context.Context, userID uuid.UUID) (user.Roles, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Role.WithContext(driver.WithQueryName(ctx, "user.find_roles")).
		Select(q.Role.ID, q.Role.Name, q.Role.Code).
		Join(q.UserRole, q.UserRole.RoleID.EqCol(q.Role.ID)).
		Where(q.UserRole.UserID.Eq(userID)).
		Order(q.Role.SortKey).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	roles := make(user.Roles, len(rows))
	for i, row := range rows {
		role, err := rowToRole(row)
		if err != nil {
			return nil, err
		}
		roles[i] = role
	}

	return roles, nil
}

// rowToRole は、ロールの行をロールエンティティへ変換します。
func rowToRole(row *model.Role) (*user.Role, error) {
	entity, err := user.NewRole(row.ID, row.Name, int(row.Code))
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	return entity, nil
}
