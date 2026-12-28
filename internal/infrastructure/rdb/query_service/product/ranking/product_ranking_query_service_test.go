package ranking

import (
	"context"
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/ranking/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象（products の status_id / category_id、purchases の user_id / status_id）。
const (
	seedStatusInStock  = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategory       = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	seedUserID         = "550e8400-e29b-41d4-a716-446655440000"
	seedUnprocessedSID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
)

// canceledContext は、キャンセル済みのコンテキストを返します。
func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// clearSeededPurchases は、呼び出したトランザクション内で購入と購入明細を空にします。
// ランキングは購入明細テーブル全体を商品単位に集計するため、seed が投入する購入履歴が残っていると
// 上位に別の商品が並びます。削除はロールバックされるので、コミット済みの seed は失われません。
func clearSeededPurchases(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	_, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "test.clear_purchase_details")).
		Where(q.PurchaseDetail.ID.IsNotNull()).
		Delete()
	require.NoError(t, err)
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "test.clear_purchases")).
		Where(q.Purchase.ID.IsNotNull()).
		Delete()
	require.NoError(t, err)
}

// insertProduct は、FK を満たす公開商品を price（十進文字列）と name 指定で挿入します。
func insertProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, price, name string) {
	t.Helper()
	createProduct(ctx, t, db, id, price, name, ptr.To(time.Now()))
}

// insertUnpublishedProduct は、published_at が NULL（非公開）の商品を挿入します。
func insertUnpublishedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, price, name string) {
	t.Helper()
	createProduct(ctx, t, db, id, price, name, nil)
}

func createProduct(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, price, name string, publishedAt *time.Time,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_product")).
		Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
		Create(&model.Product{
			ID: id, Name: name, Price: decimaltestkit.MustParse(t, price), Quantity: 100,
			StatusID: mustParse(t, seedStatusInStock), CategoryID: mustParse(t, seedCategory), PublishedAt: publishedAt,
		}))
}

// insertPurchase は、集計対象となる購入を注文日時とキャンセル日時（nil 可）指定で挿入します。
func insertPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, orderedAt time.Time, canceledAt *time.Time,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase")).
		Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID: id, Code: "ranking-test-" + id.String(), UserID: mustParse(t, seedUserID), StatusID: mustParse(t, seedUnprocessedSID),
			SubtotalAmount: 1000, TaxAmount: 100, TotalAmount: 1100, DiscountAmount: 0, OrderedAt: orderedAt, CanceledAt: canceledAt,
		}))
}

// insertDetail は、購入明細を数量指定で挿入します。
func insertDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id, purchaseID, productID uuid.UUID, quantity int32) {
	t.Helper()
	insertDetailPriced(ctx, t, db, id, purchaseID, productID, quantity, "10")
}

// insertDetailPriced は、単価を指定して明細を投入します。金額軸の集計はサブセントの桁で結果が変わるため、
// 数量軸のテストが使う固定単価とは別に単価を差し替えられる形が要ります。
func insertDetailPriced(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	id, purchaseID, productID uuid.UUID, quantity int32, unitPrice string,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "test.create_purchase_detail")).
		Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
		Create(&model.PurchaseDetail{
			ID: id, PurchaseID: purchaseID, ProductID: productID, Quantity: quantity, UnitPrice: decimaltestkit.MustParse(t, unitPrice),
		}))
}

// mustWindow は、境界の指定から検証済みの集計対象期間を組み立てます。
func mustWindow(t *testing.T, bounds timewindow.Bounds) timewindow.Window {
	t.Helper()
	w, err := timewindow.New(bounds)
	require.NoError(t, err)
	return w
}

func Test_service_ListQuantityRanking(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	now := time.Now()
	svc := &service{db: testDB, tracer: lt}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数購入にまたがる同一商品の数量を合算し販売数量の降順でname/priceと共に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productA := mustParse(t, "a1000000-0000-4000-8000-000000000001")
				productB := mustParse(t, "a1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, productA, "19.99", "商品A")
				insertProduct(ctx, t, testDB, productB, "5.50", "商品B")

				purchase1 := mustParse(t, "a1000000-0000-4000-8000-0000000000f1")
				purchase2 := mustParse(t, "a1000000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, purchase1, now, nil)
				insertPurchase(ctx, t, testDB, purchase2, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "a1000000-0000-4000-8000-0000000000d1"), purchase1, productA, 3)
				insertDetail(ctx, t, testDB, mustParse(t, "a1000000-0000-4000-8000-0000000000d2"), purchase2, productA, 5)
				insertDetail(ctx, t, testDB, mustParse(t, "a1000000-0000-4000-8000-0000000000d3"), purchase1, productB, 4)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, productA, got[0].ProductID)
				assert.Equal(t, "商品A", got[0].Name)
				assert.Equal(t, "19.99", got[0].Price.String())
				assert.Equal(t, int64(8), got[0].SoldQuantity)
				assert.Equal(t, productB, got[1].ProductID)
				assert.Equal(t, "5.5", got[1].Price.String())
				assert.Equal(t, int64(4), got[1].SoldQuantity)
			})
		})

		t.Run("キャンセル済みの購入は除外し未払いの購入は含める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productC := mustParse(t, "b1000000-0000-4000-8000-000000000001")
				productD := mustParse(t, "b1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, productC, "10", "商品C")
				insertProduct(ctx, t, testDB, productD, "10", "商品D")

				canceledAt := now
				canceledPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f1")
				unpaidPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f2")
				normalPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, testDB, canceledPurchase, now, &canceledAt)
				insertPurchase(ctx, t, testDB, unpaidPurchase, now, nil)
				insertPurchase(ctx, t, testDB, normalPurchase, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "b1000000-0000-4000-8000-0000000000d1"), canceledPurchase, productC, 100)
				insertDetail(ctx, t, testDB, mustParse(t, "b1000000-0000-4000-8000-0000000000d2"), unpaidPurchase, productC, 2)
				insertDetail(ctx, t, testDB, mustParse(t, "b1000000-0000-4000-8000-0000000000d3"), normalPurchase, productD, 1)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, productC, got[0].ProductID)
				assert.Equal(t, int64(2), got[0].SoldQuantity)
				assert.Equal(t, productD, got[1].ProductID)
				assert.Equal(t, int64(1), got[1].SoldQuantity)
			})
		})

		t.Run("同一販売数量は商品IDの昇順で安定的に並ぶ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productLow := mustParse(t, "c1000000-0000-4000-8000-000000000001")
				productHigh := mustParse(t, "c1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, productLow, "10", "商品Low")
				insertProduct(ctx, t, testDB, productHigh, "10", "商品High")

				purchase := mustParse(t, "c1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, purchase, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "c1000000-0000-4000-8000-0000000000d1"), purchase, productLow, 5)
				insertDetail(ctx, t, testDB, mustParse(t, "c1000000-0000-4000-8000-0000000000d2"), purchase, productHigh, 5)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, productLow, got[0].ProductID)
				assert.Equal(t, productHigh, got[1].ProductID)
			})
		})

		t.Run("period=30dは注文日時が直近30日以内の購入のみ集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "d1000000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "商品E")

				recentPurchase := mustParse(t, "d1000000-0000-4000-8000-0000000000f1")
				oldPurchase := mustParse(t, "d1000000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, recentPurchase, now, nil)
				insertPurchase(ctx, t, testDB, oldPurchase, now.Add(-60*24*time.Hour), nil)
				insertDetail(ctx, t, testDB, mustParse(t, "d1000000-0000-4000-8000-0000000000d1"), recentPurchase, product, 7)
				insertDetail(ctx, t, testDB, mustParse(t, "d1000000-0000-4000-8000-0000000000d2"), oldPurchase, product, 50)

				gotAll, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, gotAll, 1)
				assert.Equal(t, int64(57), gotAll[0].SoldQuantity)

				got30d, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{After: ptr.To(now.Add(-30 * 24 * time.Hour))}),
					Limit:  10,
				})
				require.NoError(t, err)
				require.Len(t, got30d, 1)
				assert.Equal(t, int64(7), got30d[0].SoldQuantity)
			})
		})

		t.Run("下限は境界ちょうどの注文を含み境界より古い注文を除外する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "aa100000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "境界商品")

				boundary := now.Add(-30 * 24 * time.Hour)
				insidePurchase := mustParse(t, "aa100000-0000-4000-8000-0000000000f1")
				outsidePurchase := mustParse(t, "aa100000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, insidePurchase, boundary, nil)
				insertPurchase(ctx, t, testDB, outsidePurchase, boundary.Add(-time.Second), nil)
				insertDetail(ctx, t, testDB, mustParse(t, "aa100000-0000-4000-8000-0000000000d1"), insidePurchase, product, 3)
				insertDetail(ctx, t, testDB, mustParse(t, "aa100000-0000-4000-8000-0000000000d2"), outsidePurchase, product, 40)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{After: &boundary}),
					Limit:  10,
				})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(3), got[0].SoldQuantity)
			})
		})

		t.Run("上限は境界ちょうどの注文を除外し境界より前の注文を含む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "aa200000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "上限境界商品")

				boundary := now.Add(-24 * time.Hour)
				insidePurchase := mustParse(t, "aa200000-0000-4000-8000-0000000000f1")
				onBoundaryPurchase := mustParse(t, "aa200000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, insidePurchase, boundary.Add(-time.Second), nil)
				insertPurchase(ctx, t, testDB, onBoundaryPurchase, boundary, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "aa200000-0000-4000-8000-0000000000d1"), insidePurchase, product, 5)
				insertDetail(ctx, t, testDB, mustParse(t, "aa200000-0000-4000-8000-0000000000d2"), onBoundaryPurchase, product, 60)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{Before: &boundary}),
					Limit:  10,
				})
				require.NoError(t, err)

				// 上限ちょうどの 60 個が混ざれば数量が変わるため、< が <= に化けた場合ここが赤くなる。
				require.Len(t, got, 1)
				assert.Equal(t, int64(5), got[0].SoldQuantity)
			})
		})

		t.Run("両端を指定した場合はその半開区間の注文だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "aa300000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "両端境界商品")

				after := now.Add(-48 * time.Hour)
				before := now.Add(-24 * time.Hour)
				beforeRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f1")
				inRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f2")
				afterRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, testDB, beforeRange, after.Add(-time.Second), nil)
				insertPurchase(ctx, t, testDB, inRange, after, nil)
				insertPurchase(ctx, t, testDB, afterRange, before, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "aa300000-0000-4000-8000-0000000000d1"), beforeRange, product, 70)
				insertDetail(ctx, t, testDB, mustParse(t, "aa300000-0000-4000-8000-0000000000d2"), inRange, product, 4)
				insertDetail(ctx, t, testDB, mustParse(t, "aa300000-0000-4000-8000-0000000000d3"), afterRange, product, 80)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
					Limit:  10,
				})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(4), got[0].SoldQuantity)
			})
		})

		t.Run("limitで販売数量上位N件に絞る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productTop := mustParse(t, "e1000000-0000-4000-8000-000000000001")
				productMid := mustParse(t, "e1000000-0000-4000-8000-000000000002")
				productLow := mustParse(t, "e1000000-0000-4000-8000-000000000003")
				insertProduct(ctx, t, testDB, productTop, "10", "商品Top")
				insertProduct(ctx, t, testDB, productMid, "10", "商品Mid")
				insertProduct(ctx, t, testDB, productLow, "10", "商品Low")

				purchase := mustParse(t, "e1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, purchase, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "e1000000-0000-4000-8000-0000000000d1"), purchase, productTop, 9)
				insertDetail(ctx, t, testDB, mustParse(t, "e1000000-0000-4000-8000-0000000000d2"), purchase, productMid, 5)
				insertDetail(ctx, t, testDB, mustParse(t, "e1000000-0000-4000-8000-0000000000d3"), purchase, productLow, 1)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 2})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, productTop, got[0].ProductID)
				assert.Equal(t, productMid, got[1].ProductID)

				none, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 0})
				require.NoError(t, err)
				assert.NotNil(t, none)
				assert.Empty(t, none)
			})
		})

		t.Run("非公開(published_atがNULL)の商品は購入済みでもランキングに出ない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				publishedProduct := mustParse(t, "f1000000-0000-4000-8000-000000000001")
				unpublishedProduct := mustParse(t, "f1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, publishedProduct, "10", "公開商品")
				insertUnpublishedProduct(ctx, t, testDB, unpublishedProduct, "10", "非公開商品")

				purchase := mustParse(t, "f1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, purchase, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "f1000000-0000-4000-8000-0000000000d1"), purchase, publishedProduct, 1)
				insertDetail(ctx, t, testDB, mustParse(t, "f1000000-0000-4000-8000-0000000000d2"), purchase, unpublishedProduct, 99)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, publishedProduct, got[0].ProductID)
				assert.Equal(t, int64(1), got[0].SoldQuantity)
			})
		})

		t.Run("商品の公開日時を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productID := mustParse(t, "ad100000-0000-4000-8000-000000000001")
				purchaseID := mustParse(t, "ad100000-0000-4000-8000-0000000000f1")
				publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
				createProduct(ctx, t, testDB, productID, "10", "公開日時の商品", &publishedAt)
				insertPurchase(ctx, t, testDB, purchaseID, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "ad100000-0000-4000-8000-0000000000d1"), purchaseID, productID, 1)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				require.NotNil(t, got[0].PublishedAt)
				assert.True(t, publishedAt.Equal(*got[0].PublishedAt))
			})
		})

		t.Run("集計対象の購入が無い場合は空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)
				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})

		t.Run("合計がint32を超えても、正しい数量を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "ae100000-0000-4000-8000-000000000001")
				purchase := mustParse(t, "ae100000-0000-4000-8000-0000000000f1")
				insertProduct(ctx, t, testDB, product, "10", "数量の多い商品")
				insertPurchase(ctx, t, testDB, purchase, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "ae100000-0000-4000-8000-0000000000d1"), purchase, product, math.MaxInt32)
				insertDetail(ctx, t, testDB, mustParse(t, "ae100000-0000-4000-8000-0000000000d2"), purchase, product, math.MaxInt32)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(2*math.MaxInt32), got[0].SoldQuantity)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.ListQuantityRanking(canceledContext(t), query.RankingQueryParams{Limit: 10})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, got)
		})

		t.Run("limitがint32に収まらない場合、クエリを発行せずオーバーフローエラーを返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.ListQuantityRanking(
				context.Background(),
				query.RankingQueryParams{Limit: math.MaxInt32 + 1},
			)
			require.ErrorIs(t, err, safecast.ErrOverflow)
			assert.Nil(t, got)
		})

		t.Run("limitが負なら、クエリを発行せずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := &service{
				db: testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) }), tracer: lt,
			}

			got, err := observed.ListQuantityRanking(context.Background(), query.RankingQueryParams{Limit: -1})
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
			assert.Empty(t, queries)
		})
	})
}

func Test_service_ListAmountRanking(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	now := time.Now()
	svc := &service{db: testDB, tracer: lt}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単価と数量の積を合算し金額の降順でサブセントを丸めずに返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				cheapMany := mustParse(t, "ab100000-0000-4000-8000-000000000001")
				pricyFew := mustParse(t, "ab100000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, cheapMany, "1", "安い商品")
				insertProduct(ctx, t, testDB, pricyFew, "100", "高い商品")

				pur := mustParse(t, "ab100000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, pur, now, nil)
				// 数量は安い商品が多いが、金額では高い商品が上位に来る（軸が違えば順位が変わる）。
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab100000-0000-4000-8000-0000000000d1"), pur, cheapMany, 50, "1.005")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab100000-0000-4000-8000-0000000000d2"), pur, pricyFew, 2, "100.5")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, pricyFew, got[0].ProductID)
				assert.Equal(t, "高い商品", got[0].Name)
				assert.Equal(t, "100", got[0].Price.String())
				assert.Equal(t, "201", got[0].SalesAmount.String())
				assert.Equal(t, cheapMany, got[1].ProductID)
				// 50 × 1.005 = 50.25。決済スケールへ丸めればここが 50 になり、この assert が赤くなる。
				assert.Equal(t, "50.25", got[1].SalesAmount.String())
			})
		})

		t.Run("キャンセル済みの購入は金額に含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "ab200000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "対象商品")

				canceledAt := now
				live := mustParse(t, "ab200000-0000-4000-8000-0000000000f1")
				dead := mustParse(t, "ab200000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, live, now, nil)
				insertPurchase(ctx, t, testDB, dead, now, &canceledAt)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab200000-0000-4000-8000-0000000000d1"), live, product, 2, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab200000-0000-4000-8000-0000000000d2"), dead, product, 90, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, "20", got[0].SalesAmount.String())
			})
		})

		t.Run("対象期間の外に注文された明細は金額に含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "ab300000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "期間商品")

				boundary := now.Add(-24 * time.Hour)
				inside := mustParse(t, "ab300000-0000-4000-8000-0000000000f1")
				outside := mustParse(t, "ab300000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, inside, boundary, nil)
				insertPurchase(ctx, t, testDB, outside, boundary.Add(-time.Second), nil)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab300000-0000-4000-8000-0000000000d1"), inside, product, 3, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab300000-0000-4000-8000-0000000000d2"), outside, product, 70, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{After: &boundary}),
					Limit:  10,
				})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, "30", got[0].SalesAmount.String())
			})
		})

		t.Run("非公開の商品は金額ランキングに現れない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				published := mustParse(t, "ab400000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, published, "10", "公開商品")
				unpublished := mustParse(t, "ab400000-0000-4000-8000-000000000002")
				insertUnpublishedProduct(ctx, t, testDB, unpublished, "10", "非公開商品")

				pur := mustParse(t, "ab400000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, pur, now, nil)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab400000-0000-4000-8000-0000000000d1"), pur, published, 1, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab400000-0000-4000-8000-0000000000d2"), pur, unpublished, 99, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, published, got[0].ProductID)
			})
		})
		t.Run("上限は境界ちょうどの注文を除外し境界より前の注文を含む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "ab500000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "上限境界商品")

				boundary := now.Add(-24 * time.Hour)
				inside := mustParse(t, "ab500000-0000-4000-8000-0000000000f1")
				onBoundary := mustParse(t, "ab500000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, testDB, inside, boundary.Add(-time.Second), nil)
				insertPurchase(ctx, t, testDB, onBoundary, boundary, nil)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab500000-0000-4000-8000-0000000000d1"), inside, product, 2, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab500000-0000-4000-8000-0000000000d2"), onBoundary, product, 90, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{Before: &boundary}),
					Limit:  10,
				})
				require.NoError(t, err)

				// 上限ちょうどの 900 が混ざれば金額が変わるため、< が <= に化けた場合ここが赤くなる。
				require.Len(t, got, 1)
				assert.Equal(t, "20", got[0].SalesAmount.String())
			})
		})

		t.Run("両端を指定した場合はその半開区間の注文だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				product := mustParse(t, "ab600000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, testDB, product, "10", "両端境界商品")

				after := now.Add(-48 * time.Hour)
				before := now.Add(-24 * time.Hour)
				beforeRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f1")
				inRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f2")
				afterRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, testDB, beforeRange, after.Add(-time.Second), nil)
				insertPurchase(ctx, t, testDB, inRange, after, nil)
				insertPurchase(ctx, t, testDB, afterRange, before, nil)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab600000-0000-4000-8000-0000000000d1"), beforeRange, product, 70, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab600000-0000-4000-8000-0000000000d2"), inRange, product, 4, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab600000-0000-4000-8000-0000000000d3"), afterRange, product, 80, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{
					Window: mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
					Limit:  10,
				})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, "40", got[0].SalesAmount.String())
			})
		})

		t.Run("同一売上金額は商品IDの昇順で安定的に並ぶ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				lowerID := mustParse(t, "ab700000-0000-4000-8000-000000000001")
				higherID := mustParse(t, "ab700000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, testDB, lowerID, "10", "同額商品A")
				insertProduct(ctx, t, testDB, higherID, "10", "同額商品B")

				pur := mustParse(t, "ab700000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, pur, now, nil)
				// 単価と数量の組は違うが積は等しい。金額が同じときの並びだけを見る。
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab700000-0000-4000-8000-0000000000d1"), pur, lowerID, 4, "5")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab700000-0000-4000-8000-0000000000d2"), pur, higherID, 2, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, lowerID, got[0].ProductID)
				assert.Equal(t, higherID, got[1].ProductID)
				assert.Equal(t, got[0].SalesAmount.String(), got[1].SalesAmount.String())
			})
		})

		t.Run("limitで売上金額上位N件に絞る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				top := mustParse(t, "ab800000-0000-4000-8000-000000000001")
				mid := mustParse(t, "ab800000-0000-4000-8000-000000000002")
				low := mustParse(t, "ab800000-0000-4000-8000-000000000003")
				insertProduct(ctx, t, testDB, top, "10", "金額Top")
				insertProduct(ctx, t, testDB, mid, "10", "金額Mid")
				insertProduct(ctx, t, testDB, low, "10", "金額Low")

				pur := mustParse(t, "ab800000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, testDB, pur, now, nil)
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab800000-0000-4000-8000-0000000000d1"), pur, top, 9, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab800000-0000-4000-8000-0000000000d2"), pur, mid, 5, "10")
				insertDetailPriced(ctx, t, testDB, mustParse(t, "ab800000-0000-4000-8000-0000000000d3"), pur, low, 1, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 2})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, top, got[0].ProductID)
				assert.Equal(t, mid, got[1].ProductID)
			})
		})

		t.Run("商品の公開日時を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				productID := mustParse(t, "ae100000-0000-4000-8000-000000000001")
				purchaseID := mustParse(t, "ae100000-0000-4000-8000-0000000000f1")
				publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
				createProduct(ctx, t, testDB, productID, "10", "公開日時の商品", &publishedAt)
				insertPurchase(ctx, t, testDB, purchaseID, now, nil)
				insertDetail(ctx, t, testDB, mustParse(t, "ae100000-0000-4000-8000-0000000000d1"), purchaseID, productID, 1)

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				require.NotNil(t, got[0].PublishedAt)
				assert.True(t, publishedAt.Equal(*got[0].PublishedAt))
			})
		})

		t.Run("集計対象の購入が無い場合は空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitが負なら、クエリを発行せずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := &service{
				db: testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) }), tracer: lt,
			}

			got, err := observed.ListAmountRanking(context.Background(), query.RankingQueryParams{Limit: -1})
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
			assert.Empty(t, queries)
		})

		t.Run("limitがint32に収まらない場合、クエリを発行せずオーバーフローエラーを返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.ListAmountRanking(
				context.Background(),
				query.RankingQueryParams{Limit: math.MaxInt32 + 1},
			)
			require.ErrorIs(t, err, safecast.ErrOverflow)
			assert.Nil(t, got)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.ListAmountRanking(canceledContext(t), query.RankingQueryParams{Limit: 10})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, got)
		})
	})
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &service{
		db:     testDB,
		tracer: tf.Infra(),
	}
	actual := New(testDB, tf)
	assert.Equal(t, expected, actual)
}

func Test_orderedWithin(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	after := time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)
	before := after.Add(time.Hour)
	early := mustParse(t, "bb000000-0000-4000-8000-000000000001")
	first := mustParse(t, "bb000000-0000-4000-8000-000000000002")
	late := mustParse(t, "bb000000-0000-4000-8000-000000000003")
	matched := func(t *testing.T, after, before *time.Time) []uuid.UUID {
		t.Helper()
		var ids []uuid.UUID
		txm.WithinTx(func(ctx context.Context) {
			insertPurchase(ctx, t, testDB, early, time.Date(2026, time.July, 14, 23, 59, 59, 0, time.UTC), nil)
			insertPurchase(ctx, t, testDB, first, time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC), nil)
			insertPurchase(ctx, t, testDB, late, time.Date(2026, time.July, 15, 1, 0, 0, 0, time.UTC), nil)
			q := daoquery.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.ordered_within")).
				Where(q.Purchase.ID.In(early, first, late)).
				Where(orderedWithin(q, after, before)...).
				Order(q.Purchase.ID).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
		})
		return ids
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方nilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{early, first, late}, matched(t, nil, nil))
		})

		t.Run("下限だけなら、下限ちょうどから後を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{first, late}, matched(t, &after, nil))
		})

		t.Run("上限だけなら、上限より前を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{early, first}, matched(t, nil, &before))
		})

		t.Run("両方あれば、その間だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{first}, matched(t, &after, &before))
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
			require.NoError(t, checkLimit(context.Background(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(canceledContext(t), -1), apperror.ErrCanceled)
		})
	})
}
