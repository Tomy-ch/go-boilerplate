package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// statusPaidID は、購入ステータスマスタ（migration 済み）の「支払い済み」です。発送可能の唯一の状態です。
	statusPaidID = "4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c"
	// statusShippedID は、購入ステータスマスタ（migration 済み）の「発送済み」です。
	// 発送可能でない購入が絞り込みから漏れないことの検証に用います。
	statusShippedID = "5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d"
)

// shippableProductIDs は、明細の FK 制約（product_id → products.id）を満たす seed 済み商品です。
// 集約は同一購入内での商品 ID 重複を拒むため、明細を複数持つ購入には別々の商品を割り当てます。
var shippableProductIDs = []string{
	"f211d877-36ef-41dc-aea0-72968a7d8f7e",
	"5266f905-1af4-477a-bc7c-e69729e22a2b",
}

// clearSeededPurchases は、seed の支払い済み購入が FindShippable の結果に混ざらないよう、
// ロールバックされる試験トランザクション内で購入と明細を削除します。
func clearSeededPurchases(ctx context.Context, t *testing.T, db driver.DBTX) {
	t.Helper()
	_, err := db.Exec(ctx, "DELETE FROM purchase_details")
	require.NoError(t, err)
	_, err = db.Exec(ctx, "DELETE FROM purchases")
	require.NoError(t, err)
}

// insertShippableUser は、購入の FK 制約（user_id → users.id）を満たすためのユーザーを挿入します。
func insertShippableUser(ctx context.Context, t *testing.T, db driver.DBTX, id string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO users "+
			"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, created_at, updated_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW())",
		id,
		"Shippable",
		"User",
		"shippable-"+id+"@example.com",
		"0000000000",
		"a03aaec4-3bd6-4bfb-8e47-2fbfa026d344", // 既存 seed の都道府県ID
		"City",
		"Street",
		"000-0000",
	)
	require.NoError(t, err)
}

// insertShippablePurchase は、明細 1 件を伴う購入を挿入します。集約の再構築は明細が空だと失敗するため、
// また支払い済みは paid_at を必須とするため、両方をここで満たします。
func insertShippablePurchase(
	ctx context.Context, t *testing.T, db driver.DBTX,
	id, userID, statusID string, orderedAt time.Time, detailIDs ...string,
) {
	t.Helper()

	paidAt := orderedAt.Add(time.Minute)
	shippedAt := any(nil)
	if statusID == statusShippedID {
		shippedAt = orderedAt.Add(time.Hour)
	}
	_, err := db.Exec(ctx,
		"INSERT INTO purchases "+
			"(id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, "+
			"ordered_at, paid_at, shipped_at, created_at, updated_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NOW(),NOW())",
		id, "code-"+id, userID, statusID, 1000, 100, 50, 1150, orderedAt, paidAt, shippedAt,
	)
	require.NoError(t, err)

	require.LessOrEqual(t, len(detailIDs), len(shippableProductIDs))
	for i, detailID := range detailIDs {
		_, derr := db.Exec(ctx,
			"INSERT INTO purchase_details "+
				"(id, purchase_id, product_id, quantity, unit_price, created_at, updated_at) "+
				"VALUES ($1,$2,$3,$4,$5,NOW(),NOW())",
			detailID, id, shippableProductIDs[i], 2, "500",
		)
		require.NoError(t, derr)
	}
}

func Test_repository_FindShippable(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	// seed データより必ず後ろ（新しい）に来るよう十分未来を基準にする。
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	buyer := "eeeeeeee-1111-4000-8000-000000000001"
	older := "eeeeeeee-2222-4000-8000-000000000001"
	newer := "eeeeeeee-2222-4000-8000-000000000002"
	shipped := "eeeeeeee-2222-4000-8000-000000000003"

	mustParse := func(s string) uuid.UUID {
		id, err := uuid.Parse(s)
		require.NoError(t, err)
		return id
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注文日時の順を購入IDの順より優先する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, older, buyer, statusPaidID, base.Add(time.Hour), "eeeeeeee-3333-4000-8000-000000000041")
				insertShippablePurchase(ctx, t, drv, newer, buyer, statusPaidID, base, "eeeeeeee-3333-4000-8000-000000000042")

				got, err := repo.FindShippable(ctx, 10)

				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, []uuid.UUID{mustParse(newer), mustParse(older)}, []uuid.UUID{got[0].ID(), got[1].ID()})
			})
		})

		t.Run("支払い済みのcodeが別のマスタの行に付いていても、codeで絞り込む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				unassignStatusCode(ctx, t, drv, purchase.StatusPaid.Code())
				_, err := drv.Exec(ctx, "UPDATE purchase_statuses SET code = $1 WHERE id = $2", purchase.StatusPaid.Code(), seedUnprocessedSID)
				require.NoError(t, err)
				row := newStoredPurchase(t, "paid-elsewhere")
				row.StatusID = mustParse(seedUnprocessedSID)
				detail, _ := newStoredDetails(t, "9")
				insertStoredPurchase(ctx, t, drv, mustParse(older), row, detail)
				insertStoredPurchase(ctx, t, drv, mustParse(newer), newStoredPurchase(t, "paid-no-longer"))

				got, err := repo.FindShippable(ctx, 10)

				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID())
			})
		})

		t.Run("上限で外れた購入の明細が壊れていても、影響を受けない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				detail, broken := newStoredDetails(t, "f")
				broken.UnitPrice = "-1"
				later := newStoredPurchase(t, "limit-broken")
				later.OrderedAt = later.OrderedAt.Add(time.Minute)
				insertStoredPurchase(ctx, t, drv, mustParse(older), newStoredPurchase(t, "limit-sound"), detail)
				insertStoredPurchase(ctx, t, drv, mustParse(newer), later, broken)

				got, err := repo.FindShippable(ctx, 1)

				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID())
			})
		})

		t.Run("購入が複数でも、明細は1回の問い合わせで読む", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				drv := driver.New(ctx, observed)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, older, buyer, statusPaidID, base, "eeeeeeee-3333-4000-8000-000000000051")
				insertShippablePurchase(ctx, t, drv, newer, buyer, statusPaidID, base, "eeeeeeee-3333-4000-8000-000000000052")
				queries = nil
				got, err := observedRepo.FindShippable(ctx, 10)
				if err != nil {
					return err
				}
				assert.Len(t, got, 2)
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "purchase.find_shippable", Status: "success"},
				{Name: "purchase.find_details_by_ids", Status: "success"},
			}, queries)
		})

		t.Run("同じ購入をFindByIDとLockByCodeで読んでも全部の項目が同じになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				couponID := mustParse("ec000000-0000-4000-8000-000000000003")
				insertCoupon(ctx, t, drv, couponID)
				withCoupon := newStoredPurchase(t, "routes-coupon")
				withCoupon.CouponID, withCoupon.DiscountAmount = &couponID, 77
				without := newStoredPurchase(t, "routes-plain")
				without.OrderedAt = without.OrderedAt.Add(time.Minute)
				first, second := newStoredDetails(t, "6")
				other, _ := newStoredDetails(t, "7")
				insertStoredPurchase(ctx, t, drv, mustParse(older), withCoupon, second, first)
				insertStoredPurchase(ctx, t, drv, mustParse(newer), without, other)
				want := []purchaseSnapshot{{
					ID: mustParse(older), Code: "routes-coupon", UserID: withCoupon.UserID, StatusID: withCoupon.StatusID, StatusCode: 7,
					SubtotalAmount: 10001, DiscountAmount: 77, CouponID: &couponID, TaxAmount: 1002, ShippingFee: 503, TotalAmount: 11504,
					Details: []storedDetail{first, second}, OrderedAt: withCoupon.OrderedAt, PaidAt: withCoupon.PaidAt,
				}, {
					ID: mustParse(newer), Code: "routes-plain", UserID: without.UserID, StatusID: without.StatusID, StatusCode: 7,
					SubtotalAmount: 10001, TaxAmount: 1002, ShippingFee: 503, TotalAmount: 11504,
					Details: []storedDetail{other}, OrderedAt: without.OrderedAt, PaidAt: without.PaidAt,
				}}

				got, err := repo.FindShippable(ctx, 10)

				require.NoError(t, err)
				require.Len(t, got, 2)
				for i, w := range want {
					assert.Equal(t, w, snapshotPurchase(got[i]))
					found, ferr := repo.FindByID(ctx, w.ID)
					require.NoError(t, ferr)
					assert.Equal(t, w, snapshotPurchase(found))
					locked, lerr := repo.LockByCode(ctx, w.Code)
					require.NoError(t, lerr)
					assert.Equal(t, w, snapshotPurchase(locked))
				}
			})
		})

		t.Run("limitが0の場合、nilでない空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				first, _ := newStoredDetails(t, "8")
				insertStoredPurchase(ctx, t, drv, mustParse(older), newStoredPurchase(t, "limit-zero"), first)

				got, err := repo.FindShippable(ctx, 0)

				require.NoError(t, err)
				assert.Equal(t, purchase.Purchases{}, got)
			})
		})

		t.Run("支払い済みの購入だけを注文日時の古い順に明細込みで返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, newer, buyer, statusPaidID, base.Add(time.Hour),
					"eeeeeeee-3333-4000-8000-000000000021")
				insertShippablePurchase(ctx, t, drv, older, buyer, statusPaidID, base,
					"eeeeeeee-3333-4000-8000-000000000011", "eeeeeeee-3333-4000-8000-000000000012")
				insertShippablePurchase(ctx, t, drv, shipped, buyer, statusShippedID, base.Add(-time.Hour),
					"eeeeeeee-3333-4000-8000-000000000031")

				got, err := repo.FindShippable(ctx, 10)
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, mustParse(older), got[0].ID())
				assert.Equal(t, mustParse(newer), got[1].ID())
				// 明細は購入ごとに正しく振り分けられる（一括取得の取り違えを弾く）。
				assert.Len(t, got[0].Details(), 2)
				assert.Len(t, got[1].Details(), 1)
				assert.True(t, got[0].IsShippable())
				assert.True(t, got[1].IsShippable())
			})
		})

		t.Run("limitで件数を絞る場合、古い側から打ち切る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, older, buyer, statusPaidID, base,
					"eeeeeeee-3333-4000-8000-000000000011")
				insertShippablePurchase(ctx, t, drv, newer, buyer, statusPaidID, base.Add(time.Hour),
					"eeeeeeee-3333-4000-8000-000000000021")

				got, err := repo.FindShippable(ctx, 1)
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID())
			})
		})

		t.Run("注文日時が同時刻の場合、購入IDの昇順で並びlimitもその順で打ち切る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, newer, buyer, statusPaidID, base,
					"eeeeeeee-3333-4000-8000-000000000021")
				insertShippablePurchase(ctx, t, drv, older, buyer, statusPaidID, base,
					"eeeeeeee-3333-4000-8000-000000000011")

				got, err := repo.FindShippable(ctx, 1)
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID())
			})
		})

		t.Run("発送可能な購入が無い場合、空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				insertShippablePurchase(ctx, t, drv, shipped, buyer, statusShippedID, base,
					"eeeeeeee-3333-4000-8000-000000000031")

				got, err := repo.FindShippable(ctx, 10)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の購入の明細に単価が負のものが混ざっている場合、読み飛ばさずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				broken, sound := newStoredDetails(t, "0")
				broken.UnitPrice = "-1"
				insertStoredPurchase(ctx, t, drv, mustParse(older), newStoredPurchase(t, "shippable-negative"), broken, sound)

				got, err := repo.FindShippable(ctx, 10)

				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("明細の取得だけがロック待ちで失敗すると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			detail, _ := newStoredDetails(t, "4")
			insertCommittedPurchase(t, testDB, mustParse("ea000000-0000-4000-8000-000000000009"), newStoredPurchase(t, "details-locked-4"), detail)

			err := callWhileLocked(t, testDB, lockDetailsSQL, func(ctx context.Context) error {
				_, err := repo.FindShippable(ctx, 10)
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			got, err := repo.FindShippable(ctx, 10)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limitが負数でも、ctxが取り消し済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindShippable(ctx, -1)

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindShippable(ctx, -1)
				require.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
				// SQL を送る前に断るので、tx は続けて使える。
				readDBNow(ctx, t, driver.New(ctx, testDB))
			})
		})

		t.Run("DB行がドメイン不変条件に違反する場合はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				insertShippableUser(ctx, t, drv, buyer)
				// 支払い済み status は paidAt を必須とする。paid_at を欠く行は Reconstruct の
				// 不変条件に違反する破損行で、再構築の失敗が ErrInternal へ写像される。
				_, err := drv.Exec(ctx,
					"INSERT INTO purchases "+
						"(id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, "+
						"ordered_at, created_at, updated_at) "+
						"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW())",
					older, "code-"+older, buyer, statusPaidID, 1000, 100, 50, 1150, base,
				)
				require.NoError(t, err)
				_, err = drv.Exec(ctx,
					"INSERT INTO purchase_details "+
						"(id, purchase_id, product_id, quantity, unit_price, created_at, updated_at) "+
						"VALUES ($1,$2,$3,$4,$5,NOW(),NOW())",
					"eeeeeeee-3333-4000-8000-000000000091", older, shippableProductIDs[0], 2, "500",
				)
				require.NoError(t, err)

				got, err := repo.FindShippable(ctx, 10)
				require.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})
	})
}
