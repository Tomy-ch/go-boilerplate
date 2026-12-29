// Package couponfixture は、DB を使う試験が前提にするクーポンの行を作ります。
package couponfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

const (
	seedUserID       = "550e8400-e29b-41d4-a716-446655440000"
	flatDiscountKind = 1
	allScopeKind     = 1
	defaultLifetime  = 30 * 24 * time.Hour
)

// Coupon は、作るクーポンの列の値です。省いた項目の値は InsertCoupon を参照してください。
type Coupon struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	DiscountKind  int16
	DiscountValue decimal.Decimal
	ScopeKind     int16
	ScopeTargetID *uuid.UUID
	IssuedAt      time.Time
	ExpiresAt     time.Time
	UsedAt        *time.Time
}

// InsertCoupon は、クーポンを 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
// 省いた利用者は seed の利用者、0 の値引きの種別と値は定額の 1、0 の適用範囲は全体になります。
// 省いた IssuedAt はトランザクションの時刻、ExpiresAt は IssuedAt の 720 時間後になります。
func InsertCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Coupon) uuid.UUID {
	t.Helper()

	c = complete(ctx, t, db, c)

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Coupon.WithContext(driver.WithQueryName(ctx, "couponfixture.insert_coupon")).
		Omit(q.Coupon.CreatedAt, q.Coupon.UpdatedAt).
		Create(&model.Coupon{
			ID:            c.ID,
			UserID:        c.UserID,
			DiscountKind:  c.DiscountKind,
			DiscountValue: c.DiscountValue,
			ScopeKind:     c.ScopeKind,
			ScopeTargetID: c.ScopeTargetID,
			IssuedAt:      c.IssuedAt,
			ExpiresAt:     c.ExpiresAt,
			UsedAt:        c.UsedAt,
		}))

	return c.ID
}

func complete(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Coupon) Coupon {
	t.Helper()

	if c.ID.IsNil() {
		id, err := uuid.New()
		require.NoError(t, err)
		c.ID = id
	}
	if c.UserID.IsNil() {
		id, err := uuid.Parse(seedUserID)
		require.NoError(t, err)
		c.UserID = id
	}
	if c.DiscountKind == 0 {
		c.DiscountKind = flatDiscountKind
	}
	if c.DiscountValue.IsZero() {
		c.DiscountValue = decimal.FromInt(1)
	}
	if c.ScopeKind == 0 {
		c.ScopeKind = allScopeKind
	}
	if c.IssuedAt.IsZero() {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		c.IssuedAt = now
	}
	if c.ExpiresAt.IsZero() {
		c.ExpiresAt = c.IssuedAt.Add(defaultLifetime)
	}

	return c
}
