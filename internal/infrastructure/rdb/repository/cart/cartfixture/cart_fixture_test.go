package cartfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cartID = "ee200000-0000-4000-8000-000000000001"
	itemID = "ee200000-0000-4000-8000-000000000002"

	seedUserID = "550e8400-e29b-41d4-a716-446655440000"
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

func takeCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.Cart {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cartfixture.test_take_cart")).
		Where(q.Cart.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	return row
}

func takeItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.CartItem {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cartfixture.test_take_item")).
		Where(q.CartItem.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	return row
}

func seededProductID(ctx context.Context, t *testing.T, db driver.DatabaseDriver) uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "cartfixture.test_seeded_product")).
		Order(q.Product.ID).
		Limit(1).
		Take()
	require.NoError(t, err)
	return row.ID
}

func TestInsertCart(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("利用者を渡すと、渡した期限の、その利用者のカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := mustParse(t, seedUserID)

				got := InsertCart(ctx, t, testDB, Cart{
					ID:        mustParse(t, cartID),
					UserID:    &userID,
					ExpiresAt: time.Date(2099, time.May, 1, 0, 0, 0, 0, time.UTC),
				})

				assert.Equal(t, cartID, got.String())
				row := takeCart(ctx, t, testDB, got)
				assert.Equal(t, &userID, row.UserID)
				assert.Nil(t, row.SessionToken)
				assert.Equal(t, time.Date(2099, time.May, 1, 0, 0, 0, 0, time.UTC), row.ExpiresAt.UTC())
			})
		})

		t.Run("トークンを渡すと、そのトークンのゲストのカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				row := takeCart(ctx, t, testDB, InsertCart(ctx, t, testDB, Cart{SessionToken: new("fixture-token")}))

				assert.Nil(t, row.UserID)
				assert.Equal(t, new("fixture-token"), row.SessionToken)
			})
		})

		t.Run("何も渡さなければ、ID から作ったトークンの、1 日後に切れるゲストのカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				before := time.Now()

				got := InsertCart(ctx, t, testDB, Cart{})

				assert.False(t, got.IsNil())
				row := takeCart(ctx, t, testDB, got)
				assert.Nil(t, row.UserID)
				assert.Equal(t, new("session-"+got.String()), row.SessionToken)
				assert.WithinRange(t, row.ExpiresAt, before.Add(24*time.Hour-time.Second), time.Now().Add(24*time.Hour+time.Second))
				assert.False(t, row.CreatedAt.IsZero())
				assert.Equal(t, row.CreatedAt, row.UpdatedAt)
			})
		})
	})
}

func TestInsertCartItem(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := seededProductID(ctx, t, testDB)

				got := InsertCartItem(ctx, t, testDB, CartItem{
					ID:        mustParse(t, itemID),
					CartID:    InsertCart(ctx, t, testDB, Cart{ID: mustParse(t, cartID)}),
					ProductID: productID,
					Quantity:  7,
					AddedAt:   time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
				})

				assert.Equal(t, itemID, got.String())
				row := takeItem(ctx, t, testDB, got)
				assert.Equal(t, cartID, row.CartID.String())
				assert.Equal(t, productID, row.ProductID)
				assert.Equal(t, int32(7), row.Quantity)
				assert.Equal(t, time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC), row.AddedAt.UTC())
				assert.True(t, row.CreatedAt.After(row.AddedAt))
				assert.Equal(t, row.CreatedAt, row.UpdatedAt)
			})
		})

		t.Run("ID・数量・追加日時を省くと、新しい ID で、数量は 1、追加日時は DB の既定値になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				before := time.Now()

				got := InsertCartItem(ctx, t, testDB, CartItem{
					CartID:    InsertCart(ctx, t, testDB, Cart{}),
					ProductID: seededProductID(ctx, t, testDB),
				})

				assert.False(t, got.IsNil())
				row := takeItem(ctx, t, testDB, got)
				assert.Equal(t, int32(1), row.Quantity)
				assert.WithinRange(t, row.AddedAt, before.Add(-time.Minute), time.Now().Add(time.Minute))
				assert.Equal(t, row.CreatedAt, row.AddedAt)
			})
		})
	})
}

func Test_completeCart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目は変えず、利用者のカートにトークンを足さない", func(t *testing.T) {
			t.Parallel()

			want := Cart{
				ID:        mustParse(t, cartID),
				UserID:    new(mustParse(t, seedUserID)),
				ExpiresAt: time.Date(2099, time.May, 1, 0, 0, 0, 0, time.UTC),
			}

			assert.Equal(t, want, completeCart(t, want))
		})

		t.Run("所有者もトークンも無ければ、ID から作ったトークンと、24 時間後の期限を入れる", func(t *testing.T) {
			t.Parallel()

			before := time.Now()

			got := completeCart(t, Cart{ID: mustParse(t, cartID)})

			assert.Nil(t, got.UserID)
			assert.Equal(t, new("session-"+cartID), got.SessionToken)
			assert.WithinRange(t, got.ExpiresAt, before.Add(24*time.Hour), time.Now().Add(24*time.Hour))
		})
	})
}

func Test_completeCartItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目は変えない", func(t *testing.T) {
			t.Parallel()

			want := CartItem{
				ID:       mustParse(t, itemID),
				CartID:   mustParse(t, cartID),
				Quantity: 7,
				AddedAt:  time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
			}

			assert.Equal(t, want, completeCartItem(t, want))
		})

		t.Run("省いた数量は 1 にし、追加日時はゼロのままにする", func(t *testing.T) {
			t.Parallel()

			got := completeCartItem(t, CartItem{ID: mustParse(t, itemID)})

			assert.Equal(t, CartItem{ID: mustParse(t, itemID), Quantity: 1}, got)
		})
	})
}

func Test_orNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ID があれば、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, cartID, orNew(t, mustParse(t, cartID)).String())
		})

		t.Run("ID が空なら、呼ぶたびに違う ID を返す", func(t *testing.T) {
			t.Parallel()

			first := orNew(t, uuid.UUID{})

			assert.False(t, first.IsNil())
			assert.NotEqual(t, first, orNew(t, uuid.UUID{}))
		})
	})
}
