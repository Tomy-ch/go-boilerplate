// Package idempotency は、冪等性キーの永続化（boundary idempotency.Store）の RDB 実装を提供します。
package idempotency

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

// claimLockTimeout は、claim 時に並行リクエストを待つロックタイムアウト上限です。
const claimLockTimeout = "3s"

const (
	setClaimLockTimeoutSQL   = "SET LOCAL lock_timeout = '" + claimLockTimeout + "'"
	resetClaimLockTimeoutSQL = "SET LOCAL lock_timeout TO DEFAULT"
)

type store struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、idempotency.Store の RDB 実装を生成して返します。
func New(
	provider driver.DatabaseDriver,
	tf observability.TracerFactory,
) idempotencybndry.Store {
	return &store{
		db:     provider,
		tracer: tf.Infra(),
	}
}

// Claim は、claimed 行を作ります。新規に作れたら true、同一 (scope, key) の既存行があれば
// false を返します。ロック競合タイムアウト時は ErrLockTimeout を返します。
// 業務 tx 内から呼ぶこと。claim 待ち用の lock_timeout は claim 直後に既定へ戻すため、
// 同一 tx で続く業務クエリへ 3s 上限が波及しない。
func (s *store) Claim(ctx context.Context, p idempotencybndry.ClaimParams) (bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	err := driver.Gorm(driver.WithQueryName(ctx, "SetClaimLockTimeout"), s.db).Exec(setClaimLockTimeoutSQL).Error
	if err != nil {
		return false, pgerror.NormalizeError(err)
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	row := &model.IdempotencyKey{
		Scope:              p.Scope,
		IdempotencyKey:     p.Key,
		RequestMethod:      p.Method,
		RequestPath:        p.Path,
		RequestFingerprint: p.Fingerprint,
		Status:             string(idempotencybndry.StatusClaimed),
		ExpiresAt:          p.ExpiresAt,
	}
	err = q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "ClaimIdempotencyKey")).
		Clauses(
			clause.OnConflict{OnConstraint: "idempotency_keys_scope_key_unique", DoNothing: true},
			clause.Returning{Columns: []clause.Column{{Name: "id"}}},
		).
		Omit(q.IdempotencyKey.ID, q.IdempotencyKey.CreatedAt).
		Create(row)
	if pgerror.IsLockNotAvailable(err) {
		return false, idempotencybndry.ErrLockTimeout
	}
	if err != nil {
		return false, pgerror.NormalizeError(err)
	}

	// claim が失敗したときは戻さず、呼び出し側の rollback に任せる（PostgreSQL が拒んだ tx は後続の文を受け付けない）。
	err = driver.Gorm(driver.WithQueryName(ctx, "ResetClaimLockTimeout"), s.db).Exec(resetClaimLockTimeoutSQL).Error
	if err != nil {
		return false, pgerror.NormalizeError(err)
	}

	// ON CONFLICT DO NOTHING で 0 行なら id が返らない = 既存キーあり。
	return !row.ID.IsNil(), nil
}

// Get は、(scope, key) の保存済み状態を取得します。存在しなければ nil, nil。
func (s *store) Get(ctx context.Context, scope, key string) (*idempotencybndry.Record, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	row, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "GetIdempotencyKey")).
		Select(
			q.IdempotencyKey.Status,
			q.IdempotencyKey.ResponseStatus,
			q.IdempotencyKey.ResponsePayload,
			q.IdempotencyKey.RequestFingerprint,
		).
		Where(q.IdempotencyKey.Scope.Eq(scope), q.IdempotencyKey.IdempotencyKey.Eq(key)).
		Take()
	if err != nil {
		if pgerror.IsNoRows(err) {
			return nil, nil //nolint:nilnil // 「存在しない」を nil, nil で表す（呼び出し側が分岐）
		}
		return nil, pgerror.NormalizeError(err)
	}

	rec := &idempotencybndry.Record{
		Status:         idempotencybndry.Status(row.Status),
		ResponseStatus: row.ResponseStatus,
		Fingerprint:    row.RequestFingerprint,
	}
	if row.ResponsePayload != nil {
		rec.ResponsePayload = *row.ResponsePayload
	}
	return rec, nil
}

// Complete は、claimed → completed へ遷移し結果を保存します。
func (s *store) Complete(ctx context.Context, p idempotencybndry.CompleteParams) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	res, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "CompleteIdempotencyKey")).
		Where(
			q.IdempotencyKey.Scope.Eq(p.Scope),
			q.IdempotencyKey.IdempotencyKey.Eq(p.Key),
			q.IdempotencyKey.Status.Eq(string(idempotencybndry.StatusClaimed)),
		).
		UpdateSimple(
			q.IdempotencyKey.Status.Value(string(idempotencybndry.StatusCompleted)),
			q.IdempotencyKey.ResponseStatus.Value(p.ResponseStatus),
			q.IdempotencyKey.ResponsePayload.Value(p.ResponsePayload),
			q.IdempotencyKey.CompletedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	if res.RowsAffected == 0 {
		// 同一 tx で claim 済みの行が complete 対象にならない＝前提崩壊（404 ではなく内部エラー）。
		return xerrors.Wrap(apperror.ErrInternal, "complete: claimed row not found in the same transaction")
	}
	return nil
}

// DeleteExpired は、cutoff より古い行を limit 件まで削除し、削除件数を返します（GC）。
func (s *store) DeleteExpired(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return 0, err
	}

	q := query.Use(driver.Gorm(ctx, s.db))
	k := q.IdempotencyKey.As("ik")
	res, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "DeleteExpiredIdempotencyKeys")).
		Where(q.IdempotencyKey.Columns(q.IdempotencyKey.ID).In(k.WithContext(ctx).
			Select(k.ID).
			Where(k.ExpiresAt.Lt(cutoff)).
			Order(k.ExpiresAt).
			Limit(int(limit)))).
		Delete()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return res.RowsAffected, nil
}

// checkLimit は、負の件数を断ります。GORM は、負の件数では LIMIT を書かないため、期限切れの行をすべて消します。
func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}
