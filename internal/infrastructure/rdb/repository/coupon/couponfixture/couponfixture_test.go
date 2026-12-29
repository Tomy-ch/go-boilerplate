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

func newID(t *testing.T) uuid.UUID {
	t.Helper()

	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

// newRequireUncommitted は、ほかの接続から行が見えないことを確かめる関数を返します。見えた行は、共有の DB に残さないよう消します。
// 確かめは、試験のトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequireUncommitted(db driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		q := query.Use(driver.Gorm(t.Context(), db))
		res, err := q.Coupon.WithContext(driver.WithQueryName(t.Context(), "couponfixture.test_delete_committed_coupon")).
			Where(q.Coupon.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
		require.Zero(t, res.RowsAffected, "渡したトランザクションの外で行を確定させている")
	}
}

func TestInsertCoupon(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireUncommitted := newRequireUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				wantID := newID(t)
				rate, err := decimal.Parse("0.15")
				require.NoError(t, err)

				got := InsertCoupon(ctx, t, testDB, Coupon{
					ID:            wantID,
					UserID:        mustParse(t, otherUserID),
					DiscountKind:  2,
					DiscountValue: rate,
					ScopeKind:     3,
					ScopeTargetID: new(mustParse(t, targetID)),
					IssuedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
					ExpiresAt:     time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC),
					UsedAt:        new(time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)),
				})

				requireUncommitted(t, got)
				assert.Equal(t, wantID, got)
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

		t.Run("何も渡さなければ、seed の利用者の、全体に使える定額 1 の、720 時間後に切れる未使用のクーポンになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := InsertCoupon(ctx, t, testDB, Coupon{})

				requireUncommitted(t, got)
				assert.False(t, got.IsNil())
				row := takeCoupon(ctx, t, testDB, got)
				assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", row.UserID.String())
				assert.Equal(t, int16(1), row.DiscountKind)
				assert.Equal(t, "1", row.DiscountValue.String())
				assert.Equal(t, int16(1), row.ScopeKind)
				assert.Nil(t, row.ScopeTargetID)
				assert.True(t, now.Equal(row.IssuedAt))
				assert.True(t, now.Add(720*time.Hour).Equal(row.ExpiresAt))
				assert.Nil(t, row.UsedAt)
				assert.True(t, now.Equal(row.CreatedAt))
				assert.True(t, now.Equal(row.UpdatedAt))
			})
		})
	})
}

func Test_complete(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発行日時を渡して期限を省くと、期限はその 720 時間後になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got := complete(ctx, t, testDB, Coupon{IssuedAt: time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)})

				assert.Equal(t, time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC), got.IssuedAt)
				assert.Equal(t, time.Date(2026, time.May, 31, 0, 0, 0, 0, time.UTC), got.ExpiresAt)
			})
		})
	})
}
