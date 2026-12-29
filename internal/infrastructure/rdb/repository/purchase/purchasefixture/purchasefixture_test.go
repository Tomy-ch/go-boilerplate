package purchasefixture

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
	purchaseID      = "ee100000-0000-4000-8000-000000000001"
	detailID        = "ee100000-0000-4000-8000-000000000002"
	otherUserID     = "a95a2dd3-2b37-4def-8041-23d2138faccc"
	canceledStatus  = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
	generatedPrefix = "code-"
)

func takePurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.Purchase {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_take_purchase")).
		Where(q.Purchase.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	row.OrderedAt, row.CreatedAt, row.UpdatedAt = row.OrderedAt.UTC(), row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	for _, at := range []*time.Time{row.PaidAt, row.CanceledAt, row.ShippedAt, row.DeliveredAt} {
		if at != nil {
			*at = at.UTC()
		}
	}
	return row
}

func takeDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.PurchaseDetail {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_take_detail")).
		Where(q.PurchaseDetail.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	return row
}

func seededProductID(ctx context.Context, t *testing.T, db driver.DatabaseDriver) uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_seeded_product")).
		Order(q.Product.ID).
		Limit(1).
		Take()
	require.NoError(t, err)
	return row.ID
}

func seededCouponID(ctx context.Context, t *testing.T, db driver.DatabaseDriver) uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_seeded_coupon")).
		Order(q.Coupon.ID).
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

// newRequirePurchaseUncommitted は、ほかの接続から行が見えないことを確かめる関数を返します。見えた行は、共有の DB に残さないよう消します。
// 確かめは、試験のトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequirePurchaseUncommitted(db driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		q := query.Use(driver.Gorm(t.Context(), db))
		res, err := q.Purchase.WithContext(driver.WithQueryName(t.Context(), "purchasefixture.test_delete_committed_purchase")).
			Where(q.Purchase.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
		require.Zero(t, res.RowsAffected, "渡したトランザクションの外で行を確定させている")
	}
}

// newRequireDetailUncommitted は、ほかの接続から行が見えないことを確かめる関数を返します。見えた行は、共有の DB に残さないよう消します。
// 確かめは、試験のトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequireDetailUncommitted(db driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		q := query.Use(driver.Gorm(t.Context(), db))
		res, err := q.PurchaseDetail.WithContext(driver.WithQueryName(t.Context(), "purchasefixture.test_delete_committed_detail")).
			Where(q.PurchaseDetail.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
		require.Zero(t, res.RowsAffected, "渡したトランザクションの外で行を確定させている")
	}
}

func TestInsertPurchase(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requirePurchaseUncommitted := newRequirePurchaseUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				couponID := seededCouponID(ctx, t, testDB)
				wantID := newID(t)
				wantCode := "code of " + wantID.String()

				got := InsertPurchase(ctx, t, testDB, Purchase{
					ID:             wantID,
					Code:           wantCode,
					UserID:         parse(t, otherUserID),
					StatusID:       parse(t, canceledStatus),
					SubtotalAmount: 10001,
					TaxAmount:      1002,
					ShippingFee:    503,
					TotalAmount:    11504,
					DiscountAmount: 2,
					CouponID:       &couponID,
					OrderedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
					PaidAt:         new(time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC)),
					CanceledAt:     new(time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)),
					ShippedAt:      new(time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC)),
					DeliveredAt:    new(time.Date(2026, time.May, 5, 0, 0, 0, 0, time.UTC)),
					CreatedAt:      time.Date(2026, time.May, 6, 0, 0, 0, 0, time.UTC),
					UpdatedAt:      time.Date(2026, time.May, 7, 0, 0, 0, 0, time.UTC),
				})

				requirePurchaseUncommitted(t, got)
				assert.Equal(t, wantID, got)
				assert.Equal(t, &model.Purchase{
					ID:             wantID,
					Code:           wantCode,
					UserID:         parse(t, otherUserID),
					StatusID:       parse(t, canceledStatus),
					SubtotalAmount: 10001,
					TaxAmount:      1002,
					ShippingFee:    503,
					TotalAmount:    11504,
					DiscountAmount: 2,
					CouponID:       &couponID,
					OrderedAt:      time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
					PaidAt:         new(time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC)),
					CanceledAt:     new(time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)),
					ShippedAt:      new(time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC)),
					DeliveredAt:    new(time.Date(2026, time.May, 5, 0, 0, 0, 0, time.UTC)),
					CreatedAt:      time.Date(2026, time.May, 6, 0, 0, 0, 0, time.UTC),
					UpdatedAt:      time.Date(2026, time.May, 7, 0, 0, 0, 0, time.UTC),
				}, takePurchase(ctx, t, testDB, got))
			})
		})

		t.Run("何も渡さなければ、seed の利用者の未処理の購入になり、日時はトランザクションの時刻になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got := InsertPurchase(ctx, t, testDB, Purchase{})

				requirePurchaseUncommitted(t, got)
				assert.False(t, got.IsNil())
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				row := takePurchase(ctx, t, testDB, got)
				assert.Equal(t, &model.Purchase{
					ID:        got,
					Code:      generatedPrefix + got.String(),
					UserID:    parse(t, "550e8400-e29b-41d4-a716-446655440000"),
					StatusID:  parse(t, "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"),
					OrderedAt: now.UTC(),
					CreatedAt: now.UTC(),
					UpdatedAt: now.UTC(),
				}, row)
			})
		})
	})
}

func TestInsertPurchaseDetail(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireDetailUncommitted := newRequireDetailUncommitted(testDB)
	requirePurchaseUncommitted := newRequirePurchaseUncommitted(testDB)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目を、それぞれの列に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := seededProductID(ctx, t, testDB)
				wantID := newID(t)
				unitPrice, err := decimal.Parse("12.345")
				require.NoError(t, err)
				wantPurchaseID := InsertPurchase(ctx, t, testDB, Purchase{})
				requirePurchaseUncommitted(t, wantPurchaseID)

				got := InsertPurchaseDetail(ctx, t, testDB, PurchaseDetail{
					ID:         wantID,
					PurchaseID: wantPurchaseID,
					ProductID:  productID,
					Quantity:   7,
					UnitPrice:  unitPrice,
				})

				requireDetailUncommitted(t, got)
				assert.Equal(t, wantID, got)
				row := takeDetail(ctx, t, testDB, got)
				assert.Equal(t, wantPurchaseID, row.PurchaseID)
				assert.Equal(t, productID, row.ProductID)
				assert.Equal(t, int32(7), row.Quantity)
				assert.Equal(t, "12.345", row.UnitPrice.String())
			})
		})

		t.Run("ID・数量・単価を省くと、新しい ID で、数量は 1、単価は 0 になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				newPurchaseID := InsertPurchase(ctx, t, testDB, Purchase{})
				requirePurchaseUncommitted(t, newPurchaseID)

				got := InsertPurchaseDetail(ctx, t, testDB, PurchaseDetail{
					PurchaseID: newPurchaseID,
					ProductID:  seededProductID(ctx, t, testDB),
				})

				requireDetailUncommitted(t, got)
				assert.False(t, got.IsNil())
				row := takeDetail(ctx, t, testDB, got)
				assert.Equal(t, int32(1), row.Quantity)
				assert.Equal(t, "0", row.UnitPrice.String())
				assert.True(t, now.Equal(row.CreatedAt))
				assert.True(t, now.Equal(row.UpdatedAt))
			})
		})
	})
}

func countPurchases(ctx context.Context, t *testing.T, db driver.DatabaseDriver) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_count_purchases")).Count()
	require.NoError(t, err)
	return count
}

func countDetails(ctx context.Context, t *testing.T, db driver.DatabaseDriver) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchasefixture.test_count_details")).Count()
	require.NoError(t, err)
	return count
}

func TestClearPurchases(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したトランザクションの中だけで、購入と明細をすべて消す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				InsertPurchaseDetail(ctx, t, testDB, PurchaseDetail{
					PurchaseID: InsertPurchase(ctx, t, testDB, Purchase{}),
					ProductID:  seededProductID(ctx, t, testDB),
				})

				ClearPurchases(ctx, t, testDB)

				assert.Zero(t, countPurchases(ctx, t, testDB))
				assert.Zero(t, countDetails(ctx, t, testDB))
			})
			assert.NotZero(t, countPurchases(t.Context(), t, testDB), "渡したトランザクションの外で購入を消している")
			assert.NotZero(t, countDetails(t.Context(), t, testDB), "渡したトランザクションの外で明細を消している")
		})
	})
}

func Test_clearPurchases(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションが無ければ、文を送らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := clearPurchases(ctx, testDB)

			require.Error(t, err)
			require.NotErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_completePurchase(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成日時だけを渡すと、注文日時と更新日時だけをトランザクションの時刻で埋める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createdAt := time.Date(2026, time.May, 6, 0, 0, 0, 0, time.UTC)
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := completePurchase(ctx, t, testDB, Purchase{CreatedAt: createdAt})

				assert.Equal(t, createdAt, got.CreatedAt)
				assert.Equal(t, now, got.OrderedAt)
				assert.Equal(t, now, got.UpdatedAt)
			})
		})
	})
}

func Test_completePurchaseDetail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した項目は変えない", func(t *testing.T) {
			t.Parallel()

			want := PurchaseDetail{ID: parse(t, detailID), PurchaseID: parse(t, purchaseID), Quantity: 7, UnitPrice: decimal.FromInt(3)}

			assert.Equal(t, want, completePurchaseDetail(t, want))
		})

		t.Run("省いた数量は 1 にし、単価は 0 のままにする", func(t *testing.T) {
			t.Parallel()

			got := completePurchaseDetail(t, PurchaseDetail{ID: parse(t, detailID)})

			assert.Equal(t, PurchaseDetail{ID: parse(t, detailID), Quantity: 1}, got)
		})
	})
}

func Test_orNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ID があれば、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, purchaseID, orNew(t, parse(t, purchaseID)).String())
		})

		t.Run("ID が空なら、呼ぶたびに違う ID を返す", func(t *testing.T) {
			t.Parallel()

			first := orNew(t, uuid.UUID{})

			assert.False(t, first.IsNil())
			assert.NotEqual(t, first, orNew(t, uuid.UUID{}))
		})
	})
}

func Test_parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列が表す ID を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, purchaseID, parse(t, purchaseID).String())
		})
	})
}
