// Package user は、ユーザーリポジトリ（user.Repository）の RDB 実装を提供します。
package user

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/like"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、user.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) user.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindByActive は、アクティブ状態に基づいてユーザーの情報を取得します。
func (r *repository) FindByActive(ctx context.Context, active *bool, limit, offset int32) (user.Users, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	var (
		rows []*model.User
		err  error
	)
	switch {
	case active == nil:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.list_all"), r.db).Raw(listUsersSQL, limit, offset).Scan(&rows).Error
	case *active:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.list_active"), r.db).Raw(listActiveUsersSQL, limit, offset).Scan(&rows).Error
	default:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.list_deleted"), r.db).Raw(listDeletedUsersSQL, limit, offset).Scan(&rows).Error
	}
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToUsers(rows)
}

// FindFeed は、(created_at DESC, id DESC) の keyset で取得します。
func (r *repository) FindFeed(ctx context.Context, after *user.FeedCursor, limit int32) (user.Users, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.find_feed")).
		Where(q.User.DeletedAt.IsNull()).
		Where(feedAfter(q, after)...).
		Order(q.User.CreatedAt.Desc(), q.User.ID.Desc()).
		Limit(int(limit)).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToUsers(rows)
}

// SearchByKeyword は、buildLikeTokens が組み立てた ILIKE パターン列のいずれかに search_text が一致するユーザーを、
// active の値で 3 つの固定クエリ（全件 / アクティブのみ / 削除済みのみ）へ振り分けて取得します。
// keywords が空の場合は全件マッチのパターン（%）を用います。
func (r *repository) SearchByKeyword(ctx context.Context, keywords []string, active *bool, limit, offset int32) (user.Users, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	patterns := buildLikeTokens(keywords)

	var (
		rows []*model.User
		err  error
	)
	switch {
	case active == nil:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.search_all"), r.db).
			Raw(searchUsersSQL, patterns, limit, offset).Scan(&rows).Error
	case *active:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.search_active"), r.db).
			Raw(searchActiveUsersSQL, patterns, limit, offset).Scan(&rows).Error
	default:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.search_deleted"), r.db).
			Raw(searchDeletedUsersSQL, patterns, limit, offset).Scan(&rows).Error
	}
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToUsers(rows)
}

func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}

func activeConditions(q *query.Query, active *bool) []gen.Condition {
	var out []gen.Condition
	if active != nil {
		if *active {
			out = append(out, q.User.DeletedAt.IsNull())
		} else {
			out = append(out, q.User.DeletedAt.IsNotNull())
		}
	}
	return out
}

func feedAfter(q *query.Query, after *user.FeedCursor) []gen.Condition {
	var out []gen.Condition
	if after != nil {
		out = append(out,
			q.User.CreatedAt.Lte(after.CreatedAt()),
			field.Or(q.User.CreatedAt.Lt(after.CreatedAt()), q.User.ID.Lt(after.ID())),
		)
	}
	return out
}

func idAfter(q *query.Query, id *uuid.UUID) []gen.Condition {
	var out []gen.Condition
	if id != nil {
		out = append(out, q.User.ID.Gt(*id))
	}
	return out
}

// buildLikeTokens は、キーワードを部分一致の LIKE パターンへ変換します。空の場合は全件マッチの ["%"] を返します。
func buildLikeTokens(keywords []string) []string {
	if len(keywords) == 0 {
		return []string{"%"}
	}
	tokens := make([]string, len(keywords))
	for i, kw := range keywords {
		escaped := like.EscapeForLike(kw, like.DefaultLikeEscapeChar)
		tokens[i] = like.WrapContainsLikePattern(escaped)
	}
	return tokens
}

// rowToUser は、利用者の行をドメインエンティティへ変換します。
func rowToUser(u *model.User) (*user.User, error) {
	entity, err := user.New(u.ID, user.Attributes{
		FirstName:    u.FirstName,
		LastName:     u.LastName,
		Email:        u.Email,
		Phone:        u.Phone,
		PrefectureID: u.PrefectureID,
		City:         u.City,
		Street:       u.Street,
		Building:     u.Building,
		PostalCode:   u.PostalCode,
		CreatedAt:    u.CreatedAt,
		UpdatedAt:    u.UpdatedAt,
		DeletedAt:    u.DeletedAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}

// rowsToUsers は、行スライスをドメインエンティティ列へ変換します。
func rowsToUsers(rows []*model.User) (user.Users, error) {
	users := make(user.Users, len(rows))
	for i, row := range rows {
		u, err := rowToUser(row)
		if err != nil {
			return nil, err
		}
		users[i] = u
	}
	return users, nil
}

func (r *repository) Create(ctx context.Context, u *user.User) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.User.WithContext(driver.WithQueryName(ctx, "user.create")).
		Omit(q.User.DeletedAt).
		Create(&model.User{
			ID:           u.ID(),
			FirstName:    u.FirstName(),
			LastName:     u.LastName(),
			Email:        u.Email(),
			Phone:        u.Phone(),
			PrefectureID: u.PrefectureID(),
			City:         u.City(),
			Street:       u.Street(),
			Building:     u.Building(),
			PostalCode:   u.PostalCode(),
			CreatedAt:    u.CreatedAt(),
			UpdatedAt:    u.UpdatedAt(),
		}))
}

// FindByID は、IDから単一ユーザーを取得します。存在しない場合は NotFound に正規化したエラーを返します。
func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*user.User, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.User.WithContext(driver.WithQueryName(ctx, "user.find_by_id")).
		Where(q.User.ID.Eq(id), q.User.DeletedAt.IsNull()).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToUser(row)
}

// Update は、ユーザーの mutable フィールドと updatedAt / deletedAt を更新します。
// 影響行数 0 は対象不存在として pgerror.NormalizeExecResult が NotFound へ正規化します。
func (r *repository) Update(ctx context.Context, u *user.User) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	result := driver.Gorm(driver.WithQueryName(ctx, "user.update"), r.db).Exec(
		updateUserSQL,
		u.FirstName(), u.LastName(), u.Email(), u.Phone(), u.PrefectureID(), u.City(), u.Street(), u.Building(), u.PostalCode(),
		u.UpdatedAt(), u.DeletedAt(), u.ID(),
	)
	if result.Error != nil {
		return pgerror.NormalizeError(result.Error)
	}

	return pgerror.NormalizeExecResult(result.RowsAffected, nil)
}

// CountByActive は、アクティブ状態に基づいてユーザーの総件数を返します。
func (r *repository) CountByActive(ctx context.Context, active *bool) (int64, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	count, err := q.User.WithContext(driver.WithQueryName(ctx, "user.count_by_active")).
		Where(activeConditions(q, active)...).
		Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return count, nil
}

// FindDeletedBefore は、deleted_at が cutoff より古い users の ID を id 昇順で最大 limit 件返します。
// afterID=nil なら先頭から、それ以外は afterID より大きい id を返します。
func (r *repository) FindDeletedBefore(ctx context.Context, cutoff time.Time, afterID *uuid.UUID, limit int32) ([]uuid.UUID, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.find_deleted_before")).
		Select(q.User.ID).
		Where(q.User.DeletedAt.IsNotNull(), q.User.DeletedAt.Lt(cutoff)).
		Where(idAfter(q, afterID)...).
		Order(q.User.ID).
		Limit(int(limit)).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids, nil
}

func (r *repository) CountByKeyword(ctx context.Context, keywords []string, active *bool) (int64, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	patterns := buildLikeTokens(keywords)

	var (
		count int64
		err   error
	)
	switch {
	case active == nil:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.count_search_all"), r.db).Raw(countSearchUsersSQL, patterns).Take(&count).Error
	case *active:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.count_search_active"), r.db).Raw(countSearchActiveUsersSQL, patterns).Take(&count).Error
	default:
		err = driver.Gorm(driver.WithQueryName(ctx, "user.count_search_deleted"), r.db).Raw(countSearchDeletedUsersSQL, patterns).Take(&count).Error
	}
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return count, nil
}
