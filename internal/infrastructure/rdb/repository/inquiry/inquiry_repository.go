// Package inquiry は、問い合わせリポジトリ（inquiry.Repository）の RDB 実装を提供します。
// メッセージは問い合わせ集約の内側にあるため、その読み書きもこのパッケージが担います。
package inquiry

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、inquiry.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) inquiry.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindByID は、問い合わせをロックせずに取得します。存在しない場合は NotFound を返します。
func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*inquiry.Inquiry, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.find_by_id")).
		Where(q.Inquiry.ID.Eq(id)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToInquiry(row)
}

// LockByID は、問い合わせを悲観ロックして取得します。存在しない場合は NotFound を返します。
func (r *repository) LockByID(ctx context.Context, id uuid.UUID) (*inquiry.Inquiry, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.lock_by_id")).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(q.Inquiry.ID.Eq(id)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToInquiry(row)
}

// FindActiveByUserID は、利用者の問い合わせを取得します。存在しない場合は NotFound を返します。
func (r *repository) FindActiveByUserID(ctx context.Context, userID uuid.UUID) (*inquiry.Inquiry, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.find_active_by_user_id")).
		Where(q.Inquiry.UserID.Eq(userID)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToInquiry(row)
}

// CreateIfAbsent は、利用者の問い合わせが無ければ i を登録し、あれば既存のものを返します。
// 同じ利用者の作成が競合しても、一意制約違反を上げません。
func (r *repository) CreateIfAbsent(ctx context.Context, i *inquiry.Inquiry) (*inquiry.Inquiry, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row := &model.Inquiry{ID: i.ID(), UserID: i.UserID()}
	err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.create_if_absent")).
		Omit(q.Inquiry.CreatedAt, q.Inquiry.UpdatedAt).
		Clauses(
			clause.OnConflict{
				OnConstraint: "inquiries_user_id_unique",
				DoUpdates: clause.Assignments(map[string]any{
					"user_id": clause.Column{Table: "excluded", Name: "user_id"},
				}),
			},
			clause.Returning{},
		).
		Create(row)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToInquiry(row)
}

// Update は、更新日時だけを書き戻します。行の有無は問わず、影響 0 行でもエラーにしません。
func (r *repository) Update(ctx context.Context, i *inquiry.Inquiry) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.update")).
		Where(q.Inquiry.ID.Eq(i.ID())).
		UpdateSimple(q.Inquiry.UpdatedAt.Value(i.UpdatedAt()))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// ListForOperator は、運営向けに問い合わせを更新日時の新しい順で 1 ページ分再構築して返します。
// cursor が nil のときは先頭ページ、それ以外は cursor の続きを返します。
func (r *repository) ListForOperator(
	ctx context.Context,
	params inquiry.ListParams,
) ([]*inquiry.Inquiry, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, params.Limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.list_for_operator")).
		Where(afterCursor(q, params.Cursor)...).
		Order(q.Inquiry.UpdatedAt.Desc(), q.Inquiry.ID.Desc()).
		Limit(params.Limit).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	inquiries := make([]*inquiry.Inquiry, 0, len(rows))
	for _, row := range rows {
		entity, rerr := rowToInquiry(row)
		if rerr != nil {
			return nil, rerr
		}
		inquiries = append(inquiries, entity)
	}
	return inquiries, nil
}

// CreateMessage は、問い合わせへメッセージを 1 件登録します。
// 問い合わせ内の位置が重複した場合は一意制約違反を Conflict として返します。
func (r *repository) CreateMessage(
	ctx context.Context,
	inquiryID uuid.UUID,
	m *inquiry.Message,
) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.create_message")).
		Omit(q.InquiryMessage.CreatedAt).
		Create(&model.InquiryMessage{
			ID:              m.ID(),
			InquiryID:       inquiryID,
			AuthorKind:      m.Author().Kind().String(),
			AuthorSubjectID: m.Author().SubjectID(),
			Body:            m.Body(),
			StreamSequence:  m.Sequence(),
		})
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// ListMessages は、params の範囲のメッセージを位置の昇順に 1 ページ分返します。
func (r *repository) ListMessages(
	ctx context.Context,
	inquiryID uuid.UUID,
	params inquiry.HistoryParams,
) ([]*inquiry.Message, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, params.Limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.list_messages")).
		Where(q.InquiryMessage.InquiryID.Eq(inquiryID), q.InquiryMessage.StreamSequence.Lte(params.UpToSequence)).
		Where(afterSequence(q, params.AfterSequence)...).
		Order(q.InquiryMessage.StreamSequence.Asc()).
		Limit(params.Limit).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	messages := make([]*inquiry.Message, 0, len(rows))
	for _, row := range rows {
		entity, rerr := rowToMessage(row)
		if rerr != nil {
			return nil, rerr
		}
		messages = append(messages, entity)
	}
	return messages, nil
}

// FindUserIDsWithInquiries は、候補のうち問い合わせを開始したか、メッセージを送ったユーザーの ID を返します。
func (r *repository) FindUserIDsWithInquiries(ctx context.Context, userIDs []uuid.UUID) ([]uuid.UUID, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []struct {
		UserID uuid.UUID `gorm:"column:user_id"`
	}
	err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.find_user_ids_with_inquiries")).
		Select(q.Inquiry.UserID).
		Where(daoexpr.EqAny(q.Inquiry.UserID, userIDs)).
		Clauses(daoexpr.Union(q.InquiryMessage.WithContext(ctx).
			Select(q.InquiryMessage.AuthorSubjectID).
			Where(daoexpr.EqAny(q.InquiryMessage.AuthorSubjectID, userIDs)))).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.UserID
	}
	return ids, nil
}

// checkLimit は、負の件数と int32 に収まらない件数を断ります。GORM は、負の件数では LIMIT を書かずに全件を返します。
func checkLimit(ctx context.Context, limit int) error {
	if _, err := safecast.IntToInt32(limit); err != nil {
		return err
	}
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}

// afterCursor は、一覧の並びで cursor より後ろの行の条件を返します。
// 更新日時の上限を単独の条件にするのは、1 回の索引の走査の範囲にできるようにするためです。
func afterCursor(q *query.Query, cursor *inquiry.Cursor) []gen.Condition {
	var out []gen.Condition
	if cursor != nil {
		out = append(out,
			q.Inquiry.UpdatedAt.Lte(cursor.UpdatedAt),
			field.Or(q.Inquiry.UpdatedAt.Lt(cursor.UpdatedAt), q.Inquiry.ID.Lt(cursor.ID)),
		)
	}
	return out
}

func afterSequence(q *query.Query, sequence *int64) []gen.Condition {
	var out []gen.Condition
	if sequence != nil {
		out = append(out, q.InquiryMessage.StreamSequence.Gt(*sequence))
	}
	return out
}

func rowToInquiry(row *model.Inquiry) (*inquiry.Inquiry, error) {
	entity, err := inquiry.Reconstruct(row.ID, inquiry.Attributes{
		UserID:    row.UserID,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}

func rowToMessage(row *model.InquiryMessage) (*inquiry.Message, error) {
	kind, err := inquiry.NewAuthorKind(row.AuthorKind)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	author, err := inquiry.NewAuthor(kind, row.AuthorSubjectID)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	message, err := inquiry.ReconstructMessage(row.ID, inquiry.MessageAttributes{
		Author:    author,
		Body:      row.Body,
		Sequence:  row.StreamSequence,
		CreatedAt: row.CreatedAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return message, nil
}
