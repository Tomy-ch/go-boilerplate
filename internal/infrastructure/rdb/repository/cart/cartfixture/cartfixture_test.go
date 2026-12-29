package cartfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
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

func newID(t *testing.T) uuid.UUID {
	t.Helper()

	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

// newRequireCartUncommitted は、ほかの接続から行が見えないことを確かめる関数を返します。見えた行は、共有の DB に残さないよう消します。
// 確かめは、試験のトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequireCartUncommitted(db driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		q := query.Use(driver.Gorm(t.Context(), db))
		res, err := q.Cart.WithContext(driver.WithQueryName(t.Context(), "cartfixture.test_delete_committed_cart")).
			Where(q.Cart.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
		require.Zero(t, res.RowsAffected, "渡したトランザクションの外で行を確定させている")
	}
}

// newRequireItemUncommitted は、ほかの接続から行が見えないことを確かめる関数を返します。見えた行は、共有の DB に残さないよう消します。
// 確かめは、試験のトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequireItemUncommitted(db driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		q := query.Use(driver.Gorm(t.Context(), db))
		res, err := q.CartItem.WithContext(driver.WithQueryName(t.Context(), "cartfixture.test_delete_committed_item")).
			Where(q.CartItem.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
		require.Zero(t, res.RowsAffected, "渡したトランザクションの外で行を確定させている")
	}
}

func TestInsertCart(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireCartUncommitted := newRequireCartUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("利用者を渡すと、渡した期限の、その利用者のカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := userfixture.InsertUser(ctx, t, testDB, userfixture.User{})
				wantID := newID(t)

				got := InsertCart(ctx, t, testDB, Cart{
					ID:        wantID,
					UserID:    &userID,
					ExpiresAt: time.Date(2099, time.May, 1, 0, 0, 0, 0, time.UTC),
				})

				requireCartUncommitted(t, got)
				assert.Equal(t, wantID, got)
				row := takeCart(ctx, t, testDB, got)
				assert.Equal(t, &userID, row.UserID)
				assert.Nil(t, row.SessionToken)
				assert.Equal(t, time.Date(2099, time.May, 1, 0, 0, 0, 0, time.UTC), row.ExpiresAt.UTC())
			})
		})

		t.Run("トークンを渡すと、そのトークンのゲストのカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				token := "token of " + newID(t).String()

				got := InsertCart(ctx, t, testDB, Cart{SessionToken: &token})

				requireCartUncommitted(t, got)
				row := takeCart(ctx, t, testDB, got)
				assert.Nil(t, row.UserID)
				assert.Equal(t, &token, row.SessionToken)
			})
		})

		t.Run("何も渡さなければ、ID から作ったトークンの、24 時間後に切れるゲストのカートになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := InsertCart(ctx, t, testDB, Cart{})

				requireCartUncommitted(t, got)
				assert.False(t, got.IsNil())
				row := takeCart(ctx, t, testDB, got)
				assert.Nil(t, row.UserID)
				assert.Equal(t, new("session-"+got.String()), row.SessionToken)
				assert.True(t, now.Add(24*time.Hour).Equal(row.ExpiresAt))
				assert.True(t, now.Equal(row.CreatedAt))
				assert.True(t, now.Equal(row.UpdatedAt))
			})
		})
	})
}

func TestInsertCartWithItem(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireCartUncommitted := newRequireCartUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したカートに、渡した商品の明細が 1 件だけ付く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := userfixture.InsertUser(ctx, t, testDB, userfixture.User{})
				productID := seededProductID(ctx, t, testDB)
				wantID := newID(t)

				got := InsertCartWithItem(ctx, t, testDB, Cart{ID: wantID, UserID: &userID}, productID)

				requireCartUncommitted(t, got)
				assert.Equal(t, wantID, got)
				assert.Equal(t, &userID, takeCart(ctx, t, testDB, got).UserID)
				q := query.Use(driver.Gorm(ctx, testDB))
				items, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cartfixture.test_find_items")).
					Where(q.CartItem.CartID.Eq(got)).
					Find()
				require.NoError(t, err)
				require.Len(t, items, 1)
				assert.Equal(t, productID, items[0].ProductID)
				assert.Equal(t, int32(1), items[0].Quantity)
			})
		})
	})
}

func TestInsertCartItem(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireItemUncommitted := newRequireItemUncommitted(testDB)
	requireCartUncommitted := newRequireCartUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := seededProductID(ctx, t, testDB)
				wantID := newID(t)
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				addedAt := now.Add(-time.Hour)
				wantCartID := InsertCart(ctx, t, testDB, Cart{})
				requireCartUncommitted(t, wantCartID)

				got := InsertCartItem(ctx, t, testDB, CartItem{
					ID:        wantID,
					CartID:    wantCartID,
					ProductID: productID,
					Quantity:  7,
					AddedAt:   addedAt,
				})

				requireItemUncommitted(t, got)
				assert.Equal(t, wantID, got)
				row := takeItem(ctx, t, testDB, got)
				assert.Equal(t, wantCartID, row.CartID)
				assert.Equal(t, productID, row.ProductID)
				assert.Equal(t, int32(7), row.Quantity)
				assert.True(t, addedAt.Equal(row.AddedAt))
				assert.True(t, now.Equal(row.CreatedAt))
				assert.True(t, now.Equal(row.UpdatedAt))
			})
		})

		t.Run("ID・数量・追加日時を省くと、新しい ID で、数量は 1、追加日時はトランザクションの時刻になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				newCartID := InsertCart(ctx, t, testDB, Cart{})
				requireCartUncommitted(t, newCartID)

				got := InsertCartItem(ctx, t, testDB, CartItem{
					CartID:    newCartID,
					ProductID: seededProductID(ctx, t, testDB),
				})

				requireItemUncommitted(t, got)
				assert.False(t, got.IsNil())
				row := takeItem(ctx, t, testDB, got)
				assert.Equal(t, int32(1), row.Quantity)
				assert.True(t, now.Equal(row.AddedAt))
			})
		})
	})
}

func TestCreateCartItem(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した値をそのまま書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				want := CartItem{
					ID: newID(t), CartID: InsertCart(ctx, t, testDB, Cart{}), ProductID: seededProductID(ctx, t, testDB),
					Quantity: 7, AddedAt: now.Add(-time.Hour),
				}

				require.NoError(t, CreateCartItem(ctx, testDB, want))

				row := takeItem(ctx, t, testDB, want.ID)
				assert.Equal(t, want.CartID, row.CartID)
				assert.Equal(t, want.ProductID, row.ProductID)
				assert.Equal(t, want.Quantity, row.Quantity)
				assert.True(t, want.AddedAt.Equal(row.AddedAt))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数量が0なら、補わずに制約違反のエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				err = CreateCartItem(ctx, testDB, CartItem{
					ID: newID(t), CartID: InsertCart(ctx, t, testDB, Cart{}), ProductID: seededProductID(ctx, t, testDB), AddedAt: now,
				})

				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "cart_items_quantity_positive", pgErr.ConstraintName)
			})
		})
	})
}

func Test_completeCart(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("利用者のカートには、トークンを足さず、省いた期限だけを埋める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				c := Cart{ID: mustParse(t, cartID), UserID: new(mustParse(t, seedUserID))}

				got := completeCart(ctx, t, testDB, c)

				assert.Equal(t, Cart{ID: c.ID, UserID: c.UserID, ExpiresAt: now.Add(24 * time.Hour)}, got)
			})
		})
	})
}

func Test_completeCartItem(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("省いた数量は 1、追加日時はトランザクションの時刻で埋める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := completeCartItem(ctx, t, testDB, CartItem{ID: mustParse(t, itemID)})

				assert.Equal(t, CartItem{ID: mustParse(t, itemID), Quantity: 1, AddedAt: now}, got)
			})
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
