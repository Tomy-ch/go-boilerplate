package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed 由来の FK 対象。
const (
	seedStatusInStock  = "093170fb-83a2-4864-a2b3-53236eaf3597" // 商品ステータス（在庫あり）
	seedCategory       = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2" // 商品カテゴリ
	seedUserA          = "550e8400-e29b-41d4-a716-446655440000" // 購入所有者
	seedUserB          = "a95a2dd3-2b37-4def-8041-23d2138faccc" // 別ユーザー（他人）
	seedUnprocessedSID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d" // 購入ステータス（未処理）
	seedPaidSID        = "4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c" // 購入ステータス（支払い済み）
	seedCanceledSID    = "e9d72547-adfe-48d9-9037-bd1f55d4158b" // 購入ステータス（キャンセル）
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// insertProduct は、FK を満たす商品を挿入し商品 ID を返します。
func insertProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed, name, price string) uuid.UUID {
	t.Helper()
	productID := mustParse(t, seed)
	publishedAt := time.Now()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_product")).
		Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
		Create(&model.Product{
			ID: productID, Name: name, Price: decimaltestkit.MustParse(t, price), Quantity: 20,
			StatusID: mustParse(t, seedStatusInStock), CategoryID: mustParse(t, seedCategory), PublishedAt: &publishedAt,
		}))
	return productID
}

// insertPurchase は、指定ユーザー・ステータスの購入を挿入し購入 ID を返します。
// paidAt / canceledAt が非 nil の場合はそれぞれ paid_at / canceled_at をセットします。
func insertPurchase(
	ctx context.Context,
	t *testing.T,
	db driver.DatabaseDriver,
	userID, statusID uuid.UUID,
	code string,
	paidAt, canceledAt *time.Time,
) uuid.UUID {
	t.Helper()
	purchaseID, err := uuid.New()
	require.NoError(t, err)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase")).
		Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID: purchaseID, Code: code, UserID: userID, StatusID: statusID,
			SubtotalAmount: 160000, TaxAmount: 16000, ShippingFee: 500, TotalAmount: 176500, DiscountAmount: 0,
			OrderedAt: time.Now(), PaidAt: paidAt, CanceledAt: canceledAt,
		}))
	return purchaseID
}

// insertCoupon は、全体スコープ・定率のクーポンを 1 件挿入し ID を返します。
func insertCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed string, userID uuid.UUID) uuid.UUID {
	t.Helper()
	couponID := mustParse(t, seed)
	createCoupon(ctx, t, db, &model.Coupon{
		ID: couponID, UserID: userID, DiscountKind: 2, DiscountValue: decimaltestkit.MustParse(t, "0.10"), ScopeKind: 1,
	})
	return couponID
}

// createCoupon は、発行済みで期限の来ていないクーポンの行を足します。
func createCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, row *model.Coupon) {
	t.Helper()
	now := time.Now()
	row.IssuedAt, row.ExpiresAt = now.AddDate(0, 0, -1), now.AddDate(0, 0, 30)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Coupon.WithContext(driver.WithQueryName(ctx, "test.create_coupon")).
		Omit(q.Coupon.CreatedAt, q.Coupon.UpdatedAt).
		Create(row))
}

// applyCouponToPurchase は、挿入済みの購入へクーポンの適用結果を書き込みます。
func applyCouponToPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID, couponID uuid.UUID, discount int64,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	result, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.apply_coupon")).
		Where(q.Purchase.ID.Eq(purchaseID)).
		UpdateSimple(
			q.Purchase.CouponID.Value(couponID), q.Purchase.DiscountAmount.Value(discount),
			q.Purchase.TaxAmount.Value(14400), q.Purchase.TotalAmount.Value(158900),
		)
	require.NoError(t, err)
	require.Equal(t, int64(1), result.RowsAffected)
}

// insertDetail は、購入明細を 1 件挿入します。
func insertDetail(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID, productID uuid.UUID, quantity int32, unitPrice string,
) {
	t.Helper()
	purchasefixture.InsertPurchaseDetail(ctx, t, db, purchasefixture.PurchaseDetail{
		PurchaseID: purchaseID, ProductID: productID, Quantity: quantity, UnitPrice: decimaltestkit.MustParse(t, unitPrice),
	})
}

func Test_service_FindDetailByUserAndCode(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人の購入と商品名付き明細を計2文で取得する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observed := &service{db: db, tracer: lt}
			manager := driver.NewTransactionManager(db, config.NewDatabaseConfig(config.MockConfigForTest(t)),
				logging.NewTestLogger(t), system.NewSleeper())
			rollback := xerrors.New("rollback test transaction")

			err := manager.Do(t.Context(), func(ctx context.Context) error {
				userA := mustParse(t, seedUserA)
				productA := insertProduct(ctx, t, db, "e1000000-0000-4000-8000-000000000001", "商品A", "80000")
				productB := insertProduct(ctx, t, db, "e1000000-0000-4000-8000-000000000002", "商品B", "120000")
				const purchaseCode = "qs-code-ok"
				purchaseID := insertPurchase(ctx, t, db, userA, mustParse(t, seedUnprocessedSID), purchaseCode, nil, nil)
				insertDetail(ctx, t, db, purchaseID, productA, 2, "800")
				insertDetail(ctx, t, db, purchaseID, productB, 1, "1500")

				queries = nil
				got, err := observed.FindDetailByUserAndCode(ctx, userA, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "purchase_detail.find_by_user_and_code", Status: "success"},
					{Name: "purchase_detail.find_items", Status: "success"},
				}, queries)
				assert.Equal(t, purchaseID, got.ID)
				assert.Equal(t, userA, got.UserID)
				assert.Equal(t, mustParse(t, seedUnprocessedSID), got.StatusID)
				assert.Equal(t, "未処理", got.StatusName)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got.StatusCode)
				assert.Equal(t, int64(160000), got.SubtotalAmount)
				assert.Equal(t, int64(16000), got.TaxAmount)
				assert.Equal(t, int64(500), got.ShippingFee)
				assert.Equal(t, int64(176500), got.TotalAmount)
				assert.Nil(t, got.PaidAt)
				assert.Nil(t, got.CanceledAt)
				assert.Zero(t, got.DiscountAmount)
				assert.Nil(t, got.AppliedCoupon)

				require.Len(t, got.Items, 2)
				assert.Equal(t, productA, got.Items[0].ProductID)
				assert.Equal(t, "商品A", got.Items[0].ProductName)
				assert.Equal(t, 2, got.Items[0].Quantity)
				assert.Equal(t, "800", got.Items[0].UnitPrice.String())
				assert.Equal(t, productB, got.Items[1].ProductID)
				assert.Equal(t, "商品B", got.Items[1].ProductName)
				assert.Equal(t, 1, got.Items[1].Quantity)
				assert.Equal(t, "1500", got.Items[1].UnitPrice.String())
				return rollback
			})
			require.ErrorIs(t, err, rollback)
		})

		t.Run("クーポン適用済み購入は値引き額と適用クーポンを結合込みで返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := mustParse(t, seedUserA)
				productA := insertProduct(ctx, t, testDB, "e5000000-0000-4000-8000-000000000001", "商品K", "80000")
				const purchaseCode = "qs-code-coupon"
				purchaseID := insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), purchaseCode, nil, nil)
				insertDetail(ctx, t, testDB, purchaseID, productA, 2, "800")
				couponID := insertCoupon(ctx, t, testDB, "e5000000-0000-4000-8000-0000000000c1", userA)
				applyCouponToPurchase(ctx, t, testDB, purchaseID, couponID, 16000)

				got, err := svc.FindDetailByUserAndCode(ctx, userA, purchaseCode)

				require.NoError(t, err)
				assert.Equal(t, int64(16000), got.DiscountAmount)
				require.NotNil(t, got.AppliedCoupon)
				assert.Equal(t, couponID, got.AppliedCoupon.ID)
				assert.Equal(t, domaincoupon.DiscountKindRate.Code(), got.AppliedCoupon.DiscountKind)
				assert.Equal(t, "0.1", got.AppliedCoupon.DiscountValue.String())
				assert.Equal(t, domaincoupon.ScopeKindAll.Code(), got.AppliedCoupon.ScopeKind)
				assert.Nil(t, got.AppliedCoupon.DiscountMaxAmount)
				assert.Nil(t, got.AppliedCoupon.ScopeTargetID)
			})
		})

		t.Run("支払い済み購入はpaidAtを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := mustParse(t, seedUserA)
				productA := insertProduct(ctx, t, testDB, "e2000000-0000-4000-8000-000000000001", "商品P", "80000")
				paidAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
				const purchaseCode = "qs-code-paid"
				purchaseID := insertPurchase(ctx, t, testDB, userA, mustParse(t, seedPaidSID), purchaseCode, &paidAt, nil)
				insertDetail(ctx, t, testDB, purchaseID, productA, 1, "800")

				got, err := svc.FindDetailByUserAndCode(ctx, userA, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, "支払い済み", got.StatusName)
				assert.Equal(t, domainpurchase.StatusPaid.Code(), got.StatusCode)
				require.NotNil(t, got.PaidAt)
				assert.True(t, paidAt.Equal(*got.PaidAt))
				assert.Nil(t, got.CanceledAt)
			})
		})

		t.Run("キャンセル済み購入はcanceledAtを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := mustParse(t, seedUserA)
				productA := insertProduct(ctx, t, testDB, "e4000000-0000-4000-8000-000000000001", "商品C", "80000")
				canceledAt := time.Date(2026, time.July, 26, 9, 0, 0, 0, time.UTC)
				const purchaseCode = "qs-code-canceled"
				purchaseID := insertPurchase(ctx, t, testDB, userA, mustParse(t, seedCanceledSID), purchaseCode, nil, &canceledAt)
				insertDetail(ctx, t, testDB, purchaseID, productA, 1, "800")

				got, err := svc.FindDetailByUserAndCode(ctx, userA, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, "キャンセル", got.StatusName)
				assert.Equal(t, domainpurchase.StatusCanceled.Code(), got.StatusCode)
				assert.Nil(t, got.PaidAt)
				require.NotNil(t, got.CanceledAt)
				assert.True(t, canceledAt.Equal(*got.CanceledAt))
			})
		})

		t.Run("全ての列をそれぞれの項目へ写す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := mustParse(t, seedUserA)
				target := uuidtestkit.NewTestFromSalt(t, "qs_all_product")
				couponID := mustParse(t, "e6000000-0000-4000-8000-0000000000c1")
				createCoupon(ctx, t, testDB, &model.Coupon{
					ID: couponID, UserID: userA, DiscountKind: 2, DiscountValue: decimaltestkit.MustParse(t, "0.75"),
					DiscountMaxAmount: new(int64(2005)), ScopeKind: 3, ScopeTargetID: &target,
				})
				orderedAt := time.Date(2026, time.July, 1, 1, 0, 0, 0, time.UTC)
				paidAt := orderedAt.Add(time.Hour)
				canceledAt := orderedAt.Add(2 * time.Hour)
				purchaseID := mustParse(t, "e6000000-0000-4000-8000-000000000001")
				q := daoquery.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase_with_all_columns")).
					Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
					Create(&model.Purchase{
						ID: purchaseID, Code: "qs-code-all", UserID: userA, StatusID: mustParse(t, seedCanceledSID), CouponID: &couponID,
						SubtotalAmount: 1001, DiscountAmount: 102, TaxAmount: 203, ShippingFee: 304, TotalAmount: 1406,
						OrderedAt: orderedAt, PaidAt: &paidAt, CanceledAt: &canceledAt,
					}))

				got, err := svc.FindDetailByUserAndCode(ctx, userA, "qs-code-all")

				require.NoError(t, err)
				assert.Equal(t, purchaseID, got.ID)
				assert.Equal(t, "qs-code-all", got.Code)
				assert.Equal(t, userA, got.UserID)
				assert.Equal(t, mustParse(t, seedCanceledSID), got.StatusID)
				assert.Equal(t, domainpurchase.StatusCanceled.Code(), got.StatusCode)
				assert.Equal(t, "キャンセル", got.StatusName)
				assert.Equal(t, int64(1001), got.SubtotalAmount)
				assert.Equal(t, int64(102), got.DiscountAmount)
				assert.Equal(t, int64(203), got.TaxAmount)
				assert.Equal(t, int64(304), got.ShippingFee)
				assert.Equal(t, int64(1406), got.TotalAmount)
				assert.True(t, orderedAt.Equal(got.OrderedAt))
				require.NotNil(t, got.PaidAt)
				assert.True(t, paidAt.Equal(*got.PaidAt))
				require.NotNil(t, got.CanceledAt)
				assert.True(t, canceledAt.Equal(*got.CanceledAt))
				require.NotNil(t, got.AppliedCoupon)
				assert.Equal(t, couponID, got.AppliedCoupon.ID)
				assert.Equal(t, 2, got.AppliedCoupon.DiscountKind)
				assert.Equal(t, "0.75", got.AppliedCoupon.DiscountValue.String())
				assert.Equal(t, new(int64(2005)), got.AppliedCoupon.DiscountMaxAmount)
				assert.Equal(t, 3, got.AppliedCoupon.ScopeKind)
				require.NotNil(t, got.AppliedCoupon.ScopeTargetID)
				assert.Equal(t, target, *got.AppliedCoupon.ScopeTargetID)
				assert.NotNil(t, got.Items)
				assert.Empty(t, got.Items)
			})
		})

		t.Run("明細は足した順でなくIDの昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := mustParse(t, seedUserA)
				productA := insertProduct(ctx, t, testDB, "ea000000-0000-4000-8000-000000000001", "商品後", "80000")
				productB := insertProduct(ctx, t, testDB, "ea000000-0000-4000-8000-000000000002", "商品先", "120000")
				const purchaseCode = "qs-code-order"
				purchaseID := insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), purchaseCode, nil, nil)
				insertDetail(ctx, t, testDB, purchaseID, productA, 1, "800")
				purchasefixture.InsertPurchaseDetail(ctx, t, testDB, purchasefixture.PurchaseDetail{
					ID: mustParse(t, "00000000-0000-4000-8000-0000000000ea"), PurchaseID: purchaseID, ProductID: productB, Quantity: 1,
					UnitPrice: decimaltestkit.MustParse(t, "1200"),
				})

				got, err := svc.FindDetailByUserAndCode(ctx, userA, purchaseCode)
				require.NoError(t, err)
				require.Len(t, got.Items, 2)
				assert.Equal(t, productB, got.Items[0].ProductID)
				assert.Equal(t, productA, got.Items[1].ProductID)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("他人の購入コードはNotFoundを返し存在を秘匿する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userB := mustParse(t, seedUserB)
				productA := insertProduct(ctx, t, testDB, "e3000000-0000-4000-8000-000000000001", "商品O", "80000")
				const purchaseCode = "qs-code-other"
				purchaseID := insertPurchase(ctx, t, testDB, userB, mustParse(t, seedUnprocessedSID), purchaseCode, nil, nil)
				insertDetail(ctx, t, testDB, purchaseID, productA, 1, "800")

				_, err := svc.FindDetailByUserAndCode(ctx, mustParse(t, seedUserA), purchaseCode)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("存在しない購入コードはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, ferr := svc.FindDetailByUserAndCode(ctx, mustParse(t, seedUserA), "qs-code-missing")
				require.ErrorIs(t, ferr, apperror.ErrNotFound)
			})
		})

		t.Run("本体の取得がキャンセルされた場合はErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := svc.FindDetailByUserAndCode(ctx, mustParse(t, seedUserA), "qs-code-canceled-context")
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, got)
		})
	})
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したクエリサービス実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)
			tf := observability.NewNoopTracerFactory(t)

			svc, ok := New(testDB, tf).(*service)
			require.True(t, ok)
			assert.Equal(t, testDB, svc.db)
			assert.NotNil(t, svc.tracer)
		})
	})
}

func Test_toPurchaseDetailItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細行を商品名込みの読み取りモデルへ写像する", func(t *testing.T) {
			t.Parallel()

			rows := []purchaseDetailItemRow{
				{
					PurchaseDetail: model.PurchaseDetail{
						ProductID: uuidtestkit.NewTestFromSalt(t, "ti_p1"), Quantity: 2, UnitPrice: decimaltestkit.MustParse(t, "800"),
					},
					ProductName: "商品A",
				},
				{
					PurchaseDetail: model.PurchaseDetail{
						ProductID: uuidtestkit.NewTestFromSalt(t, "ti_p2"), Quantity: 1, UnitPrice: decimaltestkit.MustParse(t, "1500"),
					},
					ProductName: "商品B",
				},
			}

			items, err := toPurchaseDetailItems(rows)
			require.NoError(t, err)
			require.Len(t, items, 2)
			assert.Equal(t, "商品A", items[0].ProductName)
			assert.Equal(t, 2, items[0].Quantity)
			assert.Equal(t, "800", items[0].UnitPrice.String())
			assert.Equal(t, "商品B", items[1].ProductName)
			assert.Equal(t, 1, items[1].Quantity)
			assert.Equal(t, "1500", items[1].UnitPrice.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単価が負の行はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			rows := []purchaseDetailItemRow{
				{
					PurchaseDetail: model.PurchaseDetail{
						ProductID: uuidtestkit.NewTestFromSalt(t, "ti_neg"), Quantity: 1, UnitPrice: decimaltestkit.MustParse(t, "-1"),
					},
					ProductName: "商品N",
				},
			}

			_, err := toPurchaseDetailItems(rows)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_toAppliedCoupon(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合で解決したクーポンを読み取りモデルへ写す", func(t *testing.T) {
			t.Parallel()

			couponID := uuidtestkit.NewTestFromSalt(t, "qs_coupon")
			target := uuidtestkit.NewTestFromSalt(t, "qs_category")
			value := decimaltestkit.MustParse(t, "0.10")

			got := toAppliedCoupon(&model.Coupon{
				ID:                couponID,
				DiscountKind:      2,
				DiscountValue:     value,
				DiscountMaxAmount: new(int64(2000)),
				ScopeKind:         3,
				ScopeTargetID:     &target,
			})

			require.NotNil(t, got)
			assert.Equal(t, couponID, got.ID)
			assert.Equal(t, 2, got.DiscountKind)
			assert.True(t, value.Equal(got.DiscountValue))
			assert.Equal(t, new(int64(2000)), got.DiscountMaxAmount)
			assert.Equal(t, 3, got.ScopeKind)
			require.NotNil(t, got.ScopeTargetID)
			assert.Equal(t, target, *got.ScopeTargetID)
		})

		t.Run("クーポンを適用していない購入はnilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, toAppliedCoupon(nil))
		})
	})
}
