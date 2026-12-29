// Package coupon は、クーポンリポジトリ（coupon.Repository）の RDB 実装を提供します。
package coupon

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、coupon.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) coupon.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// Create は、発行済みの集約をそのまま 1 行へ写します。受給者が存在しない場合は
// 外部キー違反が正規化された結果を返します。
func (r *repository) Create(ctx context.Context, c *coupon.Coupon) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	discountKind, err := safecast.IntToInt16(c.Discount().Kind().Code())
	if err != nil {
		return err
	}
	scopeKind, err := safecast.IntToInt16(c.Scope().Kind().Code())
	if err != nil {
		return err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.create")).
		Omit(q.Coupon.UsedAt, q.Coupon.CreatedAt, q.Coupon.UpdatedAt).
		Create(&model.Coupon{
			ID:                c.ID(),
			UserID:            c.UserID(),
			DiscountKind:      discountKind,
			DiscountValue:     c.Discount().Value(),
			DiscountMaxAmount: c.Discount().MaxAmount(),
			ScopeKind:         scopeKind,
			ScopeTargetID:     c.Scope().TargetID(),
			MinPurchaseAmount: c.MinPurchaseAmount(),
			UsableFrom:        c.UsableFrom(),
			ExpiresAt:         c.ExpiresAt(),
			IssuedAt:          c.IssuedAt(),
		}))
}

// FindByUserID は、発行日時の降順で取得します。
func (r *repository) FindByUserID(ctx context.Context, userID uuid.UUID) (coupon.Coupons, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.find_by_user_id")).
		Where(q.Coupon.UserID.Eq(userID)).
		Order(q.Coupon.IssuedAt.Desc(), q.Coupon.ID.Desc()).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	coupons := make(coupon.Coupons, len(rows))
	for i, row := range rows {
		c, cerr := rowToCoupon(row)
		if cerr != nil {
			return nil, cerr
		}
		coupons[i] = c
	}

	return coupons, nil
}

// LockByID は、悲観ロック（FOR UPDATE）で取得し、0 行は NotFound へ正規化します。
func (r *repository) LockByID(ctx context.Context, id uuid.UUID) (*coupon.Coupon, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.lock_by_id")).
		Where(q.Coupon.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToCoupon(row)
}

// UpdateUsed は、used_at IS NULL を条件に更新し、0 行を ErrUsedConcurrently へ写します。
// 0 行を NotFound へ正規化しない理由は docs/spec/domain/coupon.md の Repository Methods > UpdateUsed を参照。
func (r *repository) UpdateUsed(ctx context.Context, id uuid.UUID, usedAt time.Time) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.update_used")).
		Where(q.Coupon.ID.Eq(id), q.Coupon.UsedAt.IsNull()).
		UpdateSimple(q.Coupon.UsedAt.Value(usedAt), q.Coupon.UpdatedAt.SetCol(field.NewTime("", "").Now()))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		return coupon.ErrUsedConcurrently
	}

	return nil
}

// UpdateUnused は、used_at IS NOT NULL を条件に更新し、0 行を ErrNotUsed へ写します。
// 0 行を NotFound へ正規化しない理由は docs/spec/domain/coupon.md の Repository Methods > UpdateUnused を参照。
func (r *repository) UpdateUnused(ctx context.Context, id uuid.UUID) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.update_unused")).
		Where(q.Coupon.ID.Eq(id), q.Coupon.UsedAt.IsNotNull()).
		UpdateSimple(q.Coupon.UsedAt.Null(), q.Coupon.UpdatedAt.SetCol(field.NewTime("", "").Now()))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		return coupon.ErrNotUsed
	}

	return nil
}

// rowToCoupon は、永続化された行からクーポンを再構築します。
func rowToCoupon(row *model.Coupon) (*coupon.Coupon, error) {
	discountKind, err := coupon.NewDiscountKind(int(row.DiscountKind))
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	discount, err := coupon.NewDiscount(discountKind, row.DiscountValue)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	if row.DiscountMaxAmount != nil {
		discount, err = discount.WithMaxAmount(*row.DiscountMaxAmount)
		if err != nil {
			return nil, pgerror.NormalizeReconstructError(err)
		}
	}

	scopeKind, err := coupon.NewScopeKind(int(row.ScopeKind))
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	scope, err := coupon.NewScope(scopeKind, row.ScopeTargetID)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	c, err := coupon.Reconstruct(row.ID, coupon.Attributes{
		UserID:            row.UserID,
		Discount:          discount,
		Scope:             scope,
		MinPurchaseAmount: row.MinPurchaseAmount,
		UsableFrom:        row.UsableFrom,
		ExpiresAt:         row.ExpiresAt,
		IssuedAt:          row.IssuedAt,
	}, row.UsedAt)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	return c, nil
}
