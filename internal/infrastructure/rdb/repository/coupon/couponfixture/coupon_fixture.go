// Package couponfixture は、クーポンの行を用意するテスト用の関数を提供します。
package couponfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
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

// Coupon は、用意するクーポンの項目です。省いた項目の値は InsertCoupon を参照してください。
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

// InsertCoupon は、クーポンを 1 件挿入し、その ID を返します。
// 省いた ID は新しい UUID、UserID は seed の利用者、値引きは定額で 1、適用範囲は全体になります。
// 値引きの種別と値、適用範囲の 0 は、省いたものとして扱います。
// 省いた IssuedAt は呼び出した時刻、ExpiresAt は IssuedAt の 720 時間後になります。
func InsertCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Coupon) uuid.UUID {
	t.Helper()

	c = complete(t, c)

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

func complete(t *testing.T, c Coupon) Coupon {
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
		c.IssuedAt = time.Now()
	}
	if c.ExpiresAt.IsZero() {
		c.ExpiresAt = c.IssuedAt.Add(defaultLifetime)
	}

	return c
}
