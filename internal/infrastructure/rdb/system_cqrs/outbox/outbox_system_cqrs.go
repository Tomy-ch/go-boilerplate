// Package outbox は、outbox テーブルの永続化（boundary outbox.Store）の RDB 実装を提供します。
package outbox

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

const (
	statusPending   = "pending"
	statusPublished = "published"
	statusDead      = "dead"
)

const (
	claimPendingSQL = `SELECT
    o.id,
    o.message_id,
    o.aggregate_type,
    o.aggregate_id,
    o.event_type,
    o.payload,
    o.headers,
    o.attempts,
    o.created_at
FROM outbox AS o
WHERE o.status = 'pending'
    AND o.delivery_channel = $1
    AND o.next_attempt_at <= NOW()
    AND NOT EXISTS (
        SELECT earlier.id
        FROM outbox AS earlier
        WHERE earlier.ordering_key = o.ordering_key
            AND earlier.ordering_sequence < o.ordering_sequence
            AND earlier.status <> 'published'
    )
ORDER BY o.id
LIMIT $2
FOR UPDATE OF o SKIP LOCKED`

	replayDeadSQL = `UPDATE outbox
SET
    status = 'pending',
    attempts = 0,
    last_error = NULL,
    next_attempt_at = NOW()
WHERE status = 'dead'
    AND ($1::UUID IS NULL OR message_id = $1::UUID)`

	deletePublishedSQL = `DELETE FROM outbox
WHERE id IN (
        SELECT o.id
        FROM outbox AS o
        WHERE o.status = 'published'
            AND o.published_at < $1
        ORDER BY o.published_at
        LIMIT $2
    )`

	oldestPendingSQL = `SELECT created_at
FROM outbox
WHERE status = 'pending'
    AND delivery_channel = $1
ORDER BY created_at
LIMIT 1`

	countBlockedStreamsSQL = `SELECT COUNT(*)
FROM (
    SELECT DISTINCT ON (ordering_key) status
    FROM outbox
    WHERE delivery_channel = $1
        AND ordering_key IS NOT NULL
        AND status <> 'published'
    ORDER BY ordering_key, ordering_sequence
) AS heads
WHERE heads.status = 'dead'`
)

type (
	store struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	pendingRow struct {
		ID            int64     `gorm:"column:id"`
		MessageID     uuid.UUID `gorm:"column:message_id"`
		AggregateType string    `gorm:"column:aggregate_type"`
		AggregateID   string    `gorm:"column:aggregate_id"`
		EventType     string    `gorm:"column:event_type"`
		Payload       string    `gorm:"column:payload"`
		Headers       string    `gorm:"column:headers"`
		Attempts      int32     `gorm:"column:attempts"`
		CreatedAt     time.Time `gorm:"column:created_at"`
	}
)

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

	var rows []*pendingRow
	err := driver.Gorm(driver.WithQueryName(ctx, "ClaimPendingOutbox"), s.db).
		Raw(claimPendingSQL, channel.String(), limit).
		Scan(&rows).Error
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

	res := driver.Gorm(driver.WithQueryName(ctx, "ReplayDeadOutbox"), s.db).Exec(replayDeadSQL, messageID)
	if res.Error != nil {
		return 0, pgerror.NormalizeError(res.Error)
	}
	return res.RowsAffected, nil
}

// DeletePublished は、published_at が cutoff より古い published 行を published_at の古い順に limit 件まで
// 削除し、削除件数を返します。
func (s *store) DeletePublished(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	res := driver.Gorm(driver.WithQueryName(ctx, "DeletePublishedOutbox"), s.db).Exec(deletePublishedSQL, cutoff, limit)
	if res.Error != nil {
		return 0, pgerror.NormalizeError(res.Error)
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

	var createdAt time.Time
	err := driver.Gorm(driver.WithQueryName(ctx, "OldestPendingOutbox"), s.db).
		Raw(oldestPendingSQL, channel.String()).
		Take(&createdAt).Error
	if err != nil {
		if pgerror.IsNoRows(err) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, pgerror.NormalizeError(err)
	}
	return createdAt, true, nil
}

// CountBlockedStreams は、channel の未 publish 行を ordering_key ごとに ordering_sequence 最小の 1 行
// （DISTINCT ON）に絞り、その status が dead の ordering_key を数えます。
func (s *store) CountBlockedStreams(ctx context.Context, channel outboxbndry.Channel) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var count int64
	err := driver.Gorm(driver.WithQueryName(ctx, "CountBlockedStreamsOutbox"), s.db).
		Raw(countBlockedStreamsSQL, channel.String()).
		Take(&count).Error
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return count, nil
}
