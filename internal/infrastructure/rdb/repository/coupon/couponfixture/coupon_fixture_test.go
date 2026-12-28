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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	couponID    = "ee300000-0000-4000-8000-000000000001"
	targetID    = "ee300000-0000-4000-8000-000000000002"
	otherUserID = "a95a2dd3-2b37-4def-8041-23d2138faccc"
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

func takeCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.Coupon {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "couponfixture.test_take_coupon")).
		Where(q.Coupon.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	return row
}

func TestInsertCoupon(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				rate, err := decimal.Parse("0.15")
				require.NoError(t, err)

				got := InsertCoupon(ctx, t, testDB, Coupon{
					ID:            mustParse(t, couponID),
					UserID:        mustParse(t, otherUserID),
					DiscountKind:  2,
					DiscountValue: rate,
					ScopeKind:     3,
					ScopeTargetID: new(mustParse(t, targetID)),
					IssuedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
					ExpiresAt:     time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC),
					UsedAt:        new(time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)),
				})

				assert.Equal(t, couponID, got.String())
				row := takeCoupon(ctx, t, testDB, got)
				assert.Equal(t, otherUserID, row.UserID.String())
				assert.Equal(t, int16(2), row.DiscountKind)
				assert.Equal(t, "0.15", row.DiscountValue.String())
				assert.Equal(t, int16(3), row.ScopeKind)
				assert.Equal(t, new(mustParse(t, targetID)), row.ScopeTargetID)
				assert.Equal(t, time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC), row.IssuedAt.UTC())
				assert.Equal(t, time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC), row.ExpiresAt.UTC())
				require.NotNil(t, row.UsedAt)
				assert.Equal(t, time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC), row.UsedAt.UTC())
			})
		})

		t.Run("何も渡さなければ、seed の利用者の、全体に使える定額 1 の、30 日後に切れる未使用のクーポンになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				before := time.Now()

				got := InsertCoupon(ctx, t, testDB, Coupon{})

				assert.False(t, got.IsNil())
				row := takeCoupon(ctx, t, testDB, got)
				assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", row.UserID.String())
				assert.Equal(t, int16(1), row.DiscountKind)
				assert.Equal(t, "1", row.DiscountValue.String())
				assert.Equal(t, int16(1), row.ScopeKind)
				assert.Nil(t, row.ScopeTargetID)
				assert.WithinRange(t, row.IssuedAt, before.Add(-time.Second), time.Now().Add(time.Second))
				assert.Equal(t, 30*24*time.Hour, row.ExpiresAt.Sub(row.IssuedAt))
				assert.Nil(t, row.UsedAt)
				assert.False(t, row.CreatedAt.IsZero())
				assert.Equal(t, row.CreatedAt, row.UpdatedAt)
			})
		})
	})
}

func Test_complete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目は変えない", func(t *testing.T) {
			t.Parallel()

			want := Coupon{
				ID:            mustParse(t, couponID),
				UserID:        mustParse(t, otherUserID),
				DiscountKind:  2,
				DiscountValue: decimal.FromInt(5),
				ScopeKind:     3,
				ScopeTargetID: new(mustParse(t, targetID)),
				IssuedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
				ExpiresAt:     time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC),
				UsedAt:        new(time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)),
			}

			assert.Equal(t, want, complete(t, want))
		})

		t.Run("発行日時を渡して期限を省くと、期限はその 720 時間後になり、ほかの項目も埋まる", func(t *testing.T) {
			t.Parallel()

			got := complete(t, Coupon{ID: mustParse(t, couponID), IssuedAt: time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)})

			assert.Equal(t, Coupon{
				ID:            mustParse(t, couponID),
				UserID:        mustParse(t, "550e8400-e29b-41d4-a716-446655440000"),
				DiscountKind:  1,
				DiscountValue: decimal.FromInt(1),
				ScopeKind:     1,
				IssuedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
				ExpiresAt:     time.Date(2026, time.May, 31, 0, 0, 0, 0, time.UTC),
			}, got)
		})

		t.Run("発行日時を省くと、呼び出した時刻になる", func(t *testing.T) {
			t.Parallel()

			before := time.Now()

			got := complete(t, Coupon{})

			assert.False(t, got.ID.IsNil())
			assert.WithinRange(t, got.IssuedAt, before, time.Now())
		})
	})
}
