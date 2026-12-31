// Package user は、ユーザーリポジトリ（user.Repository）の RDB 実装を提供します。
package user

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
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

	if err := checkPage(ctx, limit, offset); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.find_by_active")).
		Where(activeConditions(q, active)...).
		Order(q.User.CreatedAt.Desc(), q.User.ID.Desc()).
		Limit(int(limit)).
		Offset(int(offset)).
		Find()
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

// SearchByKeyword は、検索テキストがいずれかのキーワードに大文字・小文字を区別せず部分一致するユーザーを取得します。
// active が nil なら全状態、true なら未削除、false なら論理削除済みが対象です。keywords が空ならキーワードで絞り込みません。
func (r *repository) SearchByKeyword(ctx context.Context, keywords []string, active *bool, limit, offset int32) (user.Users, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkPage(ctx, limit, offset); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.search_by_keyword")).
		Where(activeConditions(q, active)...).
		Where(keywordConditions(q, keywords)...).
		Order(q.User.CreatedAt.Desc(), q.User.ID.Desc()).
		Limit(int(limit)).
		Offset(int(offset)).
		Find()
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

func checkPage(ctx context.Context, limit, offset int32) error {
	if err := checkLimit(ctx, limit); err != nil {
		return err
	}
	if offset >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "offset must not be negative")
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

func keywordConditions(q *query.Query, keywords []string) []gen.Condition {
	var out []gen.Condition
	if len(keywords) > 0 {
		out = append(out, daoexpr.ILikeAny(q.User.SearchText, buildLikeTokens(keywords)))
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

func buildLikeTokens(keywords []string) []string {
	tokens := make([]string, len(keywords))
	for i, kw := range keywords {
		escaped := like.EscapeForLike(kw, like.DefaultLikeEscapeChar)
		tokens[i] = like.WrapContainsLikePattern(escaped)
	}
	return tokens
}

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

// FindByID は、ID から未削除の単一ユーザーを取得します。論理削除済み・不存在の場合は NotFound に正規化したエラーを返します。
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
// 論理削除済み・不存在の場合は NotFound に正規化したエラーを返します。
func (r *repository) Update(ctx context.Context, u *user.User) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.User.WithContext(driver.WithQueryName(ctx, "user.update")).
		Where(q.User.ID.Eq(u.ID()), q.User.DeletedAt.IsNull()).
		UpdateSimple(
			q.User.FirstName.Value(u.FirstName()),
			q.User.LastName.Value(u.LastName()),
			q.User.Email.Value(u.Email()),
			q.User.Phone.Value(u.Phone()),
			q.User.PrefectureID.Value(u.PrefectureID()),
			q.User.City.Value(u.City()),
			q.User.Street.Value(u.Street()),
			daoexpr.ValueOrNull(q.User.Building, u.Building()),
			q.User.PostalCode.Value(u.PostalCode()),
			q.User.UpdatedAt.Value(u.UpdatedAt()),
			daoexpr.ValueOrNull(q.User.DeletedAt, u.DeletedAt()),
		)

	return pgerror.NormalizeExecResult(result.RowsAffected, err)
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
	var rows []struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	err := q.User.WithContext(driver.WithQueryName(ctx, "user.find_deleted_before")).
		Select(q.User.ID).
		Where(q.User.DeletedAt.IsNotNull(), q.User.DeletedAt.Lt(cutoff)).
		Where(idAfter(q, afterID)...).
		Order(q.User.ID).
		Limit(int(limit)).
		Scan(&rows)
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

	q := query.Use(driver.Gorm(ctx, r.db))
	count, err := q.User.WithContext(driver.WithQueryName(ctx, "user.count_by_keyword")).
		Where(activeConditions(q, active)...).
		Where(keywordConditions(q, keywords)...).
		Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return count, nil
}
