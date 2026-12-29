package purchase

import (
	"context"
	"slices"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertPurchaseForUser は、指定ユーザーの購入を 1 件挿入するヘルパーです（明細は伴いません）。
func insertPurchaseForUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID, seed string) {
	t.Helper()
	purchasefixture.InsertPurchase(ctx, t, db, purchasefixture.Purchase{
		ID: mustParse(t, seed), UserID: userID, SubtotalAmount: 1000, TaxAmount: 100, TotalAmount: 1100,
	})
}

func Test_repository_FindUserIDsWithPurchases(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	// 購入を持たないユーザー（seed の Bob Brown は購入 seed を持たない）。
	const seedUserWithoutPurchaseID = "090f5b51-37ac-4413-b326-1709ae4661f4"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入を持つユーザーが複数いれば、終端の状態の購入だけの人も含めて全員を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchasefixture.ClearPurchases(ctx, t, testDB)
				active, finished := mustParse(t, seedUserID), mustParse(t, seedUserWithoutPurchaseID)
				insertPurchaseForUser(ctx, t, testDB, active, "dd000000-0000-4000-8000-000000000005")
				row := newStoredPurchase(t, "purge-finished")
				row.UserID, row.StatusID = finished, mustParse(t, seedCanceledID)
				insertStoredPurchase(ctx, t, testDB, mustParse(t, "dd000000-0000-4000-8000-000000000006"), row)

				got, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{active, finished})

				require.NoError(t, err)
				assert.ElementsMatch(t, []uuid.UUID{active, finished}, got)
			})
		})

		t.Run("IDの一覧が空でもnilでも誰も返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertPurchaseForUser(ctx, t, testDB, mustParse(t, seedUserID), "dd000000-0000-4000-8000-000000000004")

				forEmpty, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{})
				require.NoError(t, err)
				forNil, err := repo.FindUserIDsWithPurchases(ctx, nil)
				require.NoError(t, err)

				assert.Empty(t, forEmpty)
				assert.Empty(t, forNil)
			})
		})

		t.Run("購入を持つユーザーIDだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchasefixture.ClearPurchases(ctx, t, testDB)
				withPurchase := mustParse(t, seedUserID)
				withoutPurchase := mustParse(t, seedUserWithoutPurchaseID)
				insertPurchaseForUser(ctx, t, testDB, withPurchase, "dd000000-0000-4000-8000-000000000001")

				got, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{withPurchase, withoutPurchase})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{withPurchase}, got)
			})
		})

		t.Run("引数の上限の65535個を超えるIDを渡しても、購入を持つユーザーIDだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchasefixture.ClearPurchases(ctx, t, testDB)
				withPurchase := mustParse(t, seedUserID)
				insertPurchaseForUser(ctx, t, testDB, withPurchase, "dd000000-0000-4000-8000-000000000007")

				got, err := repo.FindUserIDsWithPurchases(
					ctx, slices.Repeat([]uuid.UUID{withPurchase, mustParse(t, seedUserWithoutPurchaseID)}, 32768),
				)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{withPurchase}, got)
			})
		})

		t.Run("同一ユーザーが複数の購入を持っても1件に重複排除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchasefixture.ClearPurchases(ctx, t, testDB)
				withPurchase := mustParse(t, seedUserID)
				insertPurchaseForUser(ctx, t, testDB, withPurchase, "dd000000-0000-4000-8000-000000000002")
				insertPurchaseForUser(ctx, t, testDB, withPurchase, "dd000000-0000-4000-8000-000000000003")

				got, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{withPurchase})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{withPurchase}, got)
			})
		})

		t.Run("購入を持つユーザーが1人もいなければ空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchasefixture.ClearPurchases(ctx, t, testDB)

				got, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{mustParse(t, seedUserWithoutPurchaseID)})
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindUserIDsWithPurchases(ctx, []uuid.UUID{mustParse(t, seedUserWithoutPurchaseID)})
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
