// Package outbox は、outbox テーブルの永続化（boundary outbox.Store）の RDB 実装を提供します。
package outbox

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

const (
	statusPending   = "pending"
	statusPublished = "published"
	statusDead      = "dead"
)

type store struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、outbox.Store の RDB 実装を生成して返します。
func New(
	provider driver.DatabaseDriver,
	tf observability.TracerFactory,
) outboxbndry.Store {
	return &store{
		db:     provider,
		tracer: tf.Infra(),
	}
}

// Insert は、outbox 行を 1 行 INSERT して採番された message_id を返します。Headers が空なら '{}'、
// OrderingKey が空なら ordering_key / ordering_sequence を NULL で書きます。
func (s *store) Insert(ctx context.Context, p outboxbndry.EmitParams) (uuid.UUID, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	headers := p.Headers
	if len(headers) == 0 {
		headers = []byte("{}")
	}

	var orderingKey *string
	var orderingSequence *int64
	if p.OrderingKey != "" {
		orderingKey = &p.OrderingKey
		orderingSequence = &p.OrderingSequence
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	row := &model.Outbox{
		AggregateType:    p.AggregateType,
		AggregateID:      p.AggregateID,
		EventType:        p.EventType,
		Payload:          string(p.Payload),
		Headers:          string(headers),
		DeliveryChannel:  p.Channel.String(),
		OrderingKey:      orderingKey,
		OrderingSequence: orderingSequence,
	}
	err := q.Outbox.WithContext(driver.WithQueryName(ctx, "InsertOutbox")).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "message_id"}}}).
		Omit(q.Outbox.MessageID, q.Outbox.Status, q.Outbox.Attempts, q.Outbox.CreatedAt, q.Outbox.NextAttemptAt).
		Create(row)
	if err != nil {
		return uuid.UUID{}, pgerror.NormalizeError(err)
	}
	if row.MessageID.IsNil() {
		// Create は、RETURNING が 0 行でもエラーにならない。
		return uuid.UUID{}, xerrors.Wrap(apperror.ErrInternal, "insert: message_id was not returned")
	}
	return row.MessageID, nil
}

// ClaimPending は、channel の pending 行のうち next_attempt_at が到来し、同じ ordering_key に未 publish の
// 先行 ordering_sequence が無い行を id 順に最大 limit 件、FOR UPDATE SKIP LOCKED で取得します。
func (s *store) ClaimPending(
	ctx context.Context,
	channel outboxbndry.Channel,
	limit int32,
) ([]outboxbndry.PendingMessage, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
	rows, err := o.WithContext(driver.WithQueryName(ctx, "ClaimPendingOutbox")).
		Select(o.ID, o.MessageID, o.EventType, o.Payload, o.Headers, o.Attempts, o.CreatedAt).
		Where(
			daoexpr.EqConst(o.Status, "pending"),
			o.DeliveryChannel.Eq(channel.String()),
			o.NextAttemptAt.LteCol(field.NewTime("", "").Now()),
		).
		Not(gen.Exists(earlier.WithContext(ctx).
			Select(earlier.ID).
			Where(
				earlier.OrderingKey.EqCol(o.OrderingKey),
				earlier.OrderingSequence.LtCol(o.OrderingSequence),
				daoexpr.NotEqConst(earlier.Status, "published"),
			))).
		Order(o.ID).
		Limit(int(limit)).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "SKIP LOCKED"}).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	messages := make([]outboxbndry.PendingMessage, 0, len(rows))
	for _, row := range rows {
		messages = append(messages, outboxbndry.PendingMessage{
			ID:        row.ID,
			MessageID: row.MessageID,
			EventType: row.EventType,
			Payload:   []byte(row.Payload),
			Headers:   []byte(row.Headers),
			Attempts:  row.Attempts,
			CreatedAt: row.CreatedAt,
		})
	}
	return messages, nil
}

// MarkPublished は、status = 'pending' の行だけを published へ遷移し published_at を NOW() にします。
// pending でなければ 0 行更新で成功します。
func (s *store) MarkPublished(ctx context.Context, id int64) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "MarkOutboxPublished")).
		Where(q.Outbox.ID.Eq(id), q.Outbox.Status.Eq(statusPending)).
		UpdateSimple(
			q.Outbox.Status.Value(statusPublished),
			q.Outbox.PublishedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// MarkFailed は、status = 'pending' の行だけ attempts を +1 し、last_error と next_attempt_at を書き換えます。
// pending でなければ 0 行更新で成功します。
func (s *store) MarkFailed(ctx context.Context, id int64, lastErr string, nextAttemptAt time.Time) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "MarkOutboxFailed")).
		Where(q.Outbox.ID.Eq(id), q.Outbox.Status.Eq(statusPending)).
		UpdateSimple(
			q.Outbox.Attempts.Add(1),
			q.Outbox.LastError.Value(lastErr),
			q.Outbox.NextAttemptAt.Value(nextAttemptAt),
		)
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// MarkDead は、status = 'pending' の行だけを dead へ遷移します。pending でなければ 0 行更新で成功します。
func (s *store) MarkDead(ctx context.Context, id int64) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "MarkOutboxDead")).
		Where(q.Outbox.ID.Eq(id), q.Outbox.Status.Eq(statusPending)).
		UpdateSimple(q.Outbox.Status.Value(statusDead))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// ReplayDead は、dead 行を pending へ戻して attempts = 0、last_error = NULL、next_attempt_at = NOW() にし、
// 更新件数を返します。messageID が nil なら全 dead 行が対象です。
func (s *store) ReplayDead(ctx context.Context, messageID *uuid.UUID) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	if messageID == nil {
		res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "ReplayDeadOutbox")).
			Where(daoexpr.EqConst(q.Outbox.Status, "dead")).
			UpdateSimple(
				q.Outbox.Status.Value(statusPending),
				q.Outbox.Attempts.Value(0),
				q.Outbox.LastError.Null(),
				q.Outbox.NextAttemptAt.SetCol(field.NewTime("", "").Now()),
			)
		if err != nil {
			return 0, pgerror.NormalizeError(err)
		}
		return res.RowsAffected, nil
	}

	res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "ReplayDeadOutbox")).
		Where(daoexpr.EqConst(q.Outbox.Status, "dead"), q.Outbox.MessageID.Eq(*messageID)).
		UpdateSimple(
			q.Outbox.Status.Value(statusPending),
			q.Outbox.Attempts.Value(0),
			q.Outbox.LastError.Null(),
			q.Outbox.NextAttemptAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return res.RowsAffected, nil
}

// DeletePublished は、published_at が cutoff より古い published 行を published_at の古い順に limit 件まで
// 削除し、削除件数を返します。
func (s *store) DeletePublished(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return 0, err
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	o := q.Outbox.As("o")
	res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "DeletePublishedOutbox")).
		Where(q.Outbox.Columns(q.Outbox.ID).In(o.WithContext(ctx).
			Select(o.ID).
			Where(daoexpr.EqConst(o.Status, "published"), o.PublishedAt.Lt(cutoff)).
			Order(o.PublishedAt).
			Limit(int(limit)))).
		Delete()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return res.RowsAffected, nil
}

// OldestPendingCreatedAt は、channel の pending 行のうち、最も古い created_at を返します。
// pending 行がなければ ok=false を返します。バックオフ中の行も含みます。
func (s *store) OldestPendingCreatedAt(
	ctx context.Context,
	channel outboxbndry.Channel,
) (time.Time, bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	var rows []struct {
		CreatedAt time.Time `gorm:"column:created_at"`
	}
	err := q.Outbox.WithContext(driver.WithQueryName(ctx, "OldestPendingOutbox")).
		Select(q.Outbox.CreatedAt).
		Where(daoexpr.EqConst(q.Outbox.Status, "pending"), q.Outbox.DeliveryChannel.Eq(channel.String())).
		Order(q.Outbox.CreatedAt).
		Limit(1).
		Scan(&rows)
	if err != nil {
		return time.Time{}, false, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return time.Time{}, false, nil
	}
	return rows[0].CreatedAt, true, nil
}

// CountBlockedStreams は、channel の ordering_key のうち、未 publish の行で ordering_sequence が最小のものが
// dead である ordering_key を数えます。
func (s *store) CountBlockedStreams(ctx context.Context, channel outboxbndry.Channel) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
	var row struct {
		Blocked int64 `gorm:"column:blocked"`
	}
	err := o.WithContext(driver.WithQueryName(ctx, "CountBlockedStreamsOutbox")).
		Select(o.ID.Count().As("blocked")).
		Where(
			daoexpr.EqConst(o.Status, "dead"),
			o.DeliveryChannel.Eq(channel.String()),
			o.OrderingKey.IsNotNull(),
		).
		Not(gen.Exists(earlier.WithContext(ctx).
			Select(earlier.ID).
			Where(
				earlier.DeliveryChannel.Eq(channel.String()),
				earlier.OrderingKey.EqCol(o.OrderingKey),
				earlier.OrderingSequence.LtCol(o.OrderingSequence),
				daoexpr.NotEqConst(earlier.Status, "published"),
			))).
		Scan(&row)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return row.Blocked, nil
}

// checkLimit は、負の件数を断ります。GORM は負の件数で LIMIT を省くため、DAO に渡す前に調べます。
func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}
