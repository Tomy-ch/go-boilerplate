package ranking

import (
	"context"
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/ranking/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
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
func clearSeededPurchases(ctx context.Context, t *testing.T, db driver.DBTX) {
	t.Helper()
	_, err := db.Exec(ctx, "DELETE FROM purchase_details")
	require.NoError(t, err)
	_, err = db.Exec(ctx, "DELETE FROM purchases")
	require.NoError(t, err)
}

// insertProduct は、FK を満たす公開商品を price（十進文字列）と name 指定で挿入します。
func insertProduct(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, price, name string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO products "+
			"(id, name, description, price, quantity, stock_warning_threshold, status_id, category_id, published_at) "+
			"VALUES ($1,$2,$3,$4::numeric,$5,$6,$7,$8,NOW())",
		id, name, nil, price, 100, nil, seedStatusInStock, seedCategory,
	)
	require.NoError(t, err)
}

// insertUnpublishedProduct は、published_at が NULL（非公開）の商品を挿入します。
func insertUnpublishedProduct(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, price, name string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO products "+
			"(id, name, description, price, quantity, stock_warning_threshold, status_id, category_id, published_at) "+
			"VALUES ($1,$2,$3,$4::numeric,$5,$6,$7,$8,NULL)",
		id, name, nil, price, 100, nil, seedStatusInStock, seedCategory,
	)
	require.NoError(t, err)
}

// insertPurchase は、集計対象となる購入を注文日時とキャンセル日時（nil 可）指定で挿入します。
func insertPurchase(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, orderedAt time.Time, canceledAt *time.Time) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO purchases "+
			"(id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, canceled_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)",
		id, "ranking-test-"+id.String(), mustParse(t, seedUserID), mustParse(t, seedUnprocessedSID),
		1000, 100, 0, 1100, orderedAt, canceledAt,
	)
	require.NoError(t, err)
}

// insertDetail は、購入明細を数量指定で挿入します。
func insertDetail(ctx context.Context, t *testing.T, db driver.DBTX, id, purchaseID, productID uuid.UUID, quantity int) {
	t.Helper()
	insertDetailPriced(ctx, t, db, id, purchaseID, productID, quantity, "10")
}

// insertDetailPriced は、単価を指定して明細を投入します。金額軸の集計はサブセントの桁で結果が変わるため、
// 数量軸のテストが使う固定単価とは別に単価を差し替えられる形が要ります。
func insertDetailPriced(
	ctx context.Context, t *testing.T, db driver.DBTX,
	id, purchaseID, productID uuid.UUID, quantity int, unitPrice string,
) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO purchase_details (id, purchase_id, product_id, quantity, unit_price) VALUES ($1,$2,$3,$4,$5::numeric)",
		id, purchaseID, productID, quantity, unitPrice,
	)
	require.NoError(t, err)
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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productA := mustParse(t, "a1000000-0000-4000-8000-000000000001")
				productB := mustParse(t, "a1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, productA, "19.99", "商品A")
				insertProduct(ctx, t, drv, productB, "5.50", "商品B")

				purchase1 := mustParse(t, "a1000000-0000-4000-8000-0000000000f1")
				purchase2 := mustParse(t, "a1000000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, purchase1, now, nil)
				insertPurchase(ctx, t, drv, purchase2, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "a1000000-0000-4000-8000-0000000000d1"), purchase1, productA, 3)
				insertDetail(ctx, t, drv, mustParse(t, "a1000000-0000-4000-8000-0000000000d2"), purchase2, productA, 5)
				insertDetail(ctx, t, drv, mustParse(t, "a1000000-0000-4000-8000-0000000000d3"), purchase1, productB, 4)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productC := mustParse(t, "b1000000-0000-4000-8000-000000000001")
				productD := mustParse(t, "b1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, productC, "10", "商品C")
				insertProduct(ctx, t, drv, productD, "10", "商品D")

				canceledAt := now
				canceledPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f1")
				unpaidPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f2")
				normalPurchase := mustParse(t, "b1000000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, drv, canceledPurchase, now, &canceledAt)
				insertPurchase(ctx, t, drv, unpaidPurchase, now, nil)
				insertPurchase(ctx, t, drv, normalPurchase, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "b1000000-0000-4000-8000-0000000000d1"), canceledPurchase, productC, 100)
				insertDetail(ctx, t, drv, mustParse(t, "b1000000-0000-4000-8000-0000000000d2"), unpaidPurchase, productC, 2)
				insertDetail(ctx, t, drv, mustParse(t, "b1000000-0000-4000-8000-0000000000d3"), normalPurchase, productD, 1)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productLow := mustParse(t, "c1000000-0000-4000-8000-000000000001")
				productHigh := mustParse(t, "c1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, productLow, "10", "商品Low")
				insertProduct(ctx, t, drv, productHigh, "10", "商品High")

				purchase := mustParse(t, "c1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, purchase, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "c1000000-0000-4000-8000-0000000000d1"), purchase, productLow, 5)
				insertDetail(ctx, t, drv, mustParse(t, "c1000000-0000-4000-8000-0000000000d2"), purchase, productHigh, 5)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "d1000000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "商品E")

				recentPurchase := mustParse(t, "d1000000-0000-4000-8000-0000000000f1")
				oldPurchase := mustParse(t, "d1000000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, recentPurchase, now, nil)
				insertPurchase(ctx, t, drv, oldPurchase, now.Add(-60*24*time.Hour), nil)
				insertDetail(ctx, t, drv, mustParse(t, "d1000000-0000-4000-8000-0000000000d1"), recentPurchase, product, 7)
				insertDetail(ctx, t, drv, mustParse(t, "d1000000-0000-4000-8000-0000000000d2"), oldPurchase, product, 50)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "aa100000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "境界商品")

				boundary := now.Add(-30 * 24 * time.Hour)
				insidePurchase := mustParse(t, "aa100000-0000-4000-8000-0000000000f1")
				outsidePurchase := mustParse(t, "aa100000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, insidePurchase, boundary, nil)
				insertPurchase(ctx, t, drv, outsidePurchase, boundary.Add(-time.Second), nil)
				insertDetail(ctx, t, drv, mustParse(t, "aa100000-0000-4000-8000-0000000000d1"), insidePurchase, product, 3)
				insertDetail(ctx, t, drv, mustParse(t, "aa100000-0000-4000-8000-0000000000d2"), outsidePurchase, product, 40)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "aa200000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "上限境界商品")

				boundary := now.Add(-24 * time.Hour)
				insidePurchase := mustParse(t, "aa200000-0000-4000-8000-0000000000f1")
				onBoundaryPurchase := mustParse(t, "aa200000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, insidePurchase, boundary.Add(-time.Second), nil)
				insertPurchase(ctx, t, drv, onBoundaryPurchase, boundary, nil)
				insertDetail(ctx, t, drv, mustParse(t, "aa200000-0000-4000-8000-0000000000d1"), insidePurchase, product, 5)
				insertDetail(ctx, t, drv, mustParse(t, "aa200000-0000-4000-8000-0000000000d2"), onBoundaryPurchase, product, 60)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "aa300000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "両端境界商品")

				after := now.Add(-48 * time.Hour)
				before := now.Add(-24 * time.Hour)
				beforeRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f1")
				inRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f2")
				afterRange := mustParse(t, "aa300000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, drv, beforeRange, after.Add(-time.Second), nil)
				insertPurchase(ctx, t, drv, inRange, after, nil)
				insertPurchase(ctx, t, drv, afterRange, before, nil)
				insertDetail(ctx, t, drv, mustParse(t, "aa300000-0000-4000-8000-0000000000d1"), beforeRange, product, 70)
				insertDetail(ctx, t, drv, mustParse(t, "aa300000-0000-4000-8000-0000000000d2"), inRange, product, 4)
				insertDetail(ctx, t, drv, mustParse(t, "aa300000-0000-4000-8000-0000000000d3"), afterRange, product, 80)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productTop := mustParse(t, "e1000000-0000-4000-8000-000000000001")
				productMid := mustParse(t, "e1000000-0000-4000-8000-000000000002")
				productLow := mustParse(t, "e1000000-0000-4000-8000-000000000003")
				insertProduct(ctx, t, drv, productTop, "10", "商品Top")
				insertProduct(ctx, t, drv, productMid, "10", "商品Mid")
				insertProduct(ctx, t, drv, productLow, "10", "商品Low")

				purchase := mustParse(t, "e1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, purchase, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "e1000000-0000-4000-8000-0000000000d1"), purchase, productTop, 9)
				insertDetail(ctx, t, drv, mustParse(t, "e1000000-0000-4000-8000-0000000000d2"), purchase, productMid, 5)
				insertDetail(ctx, t, drv, mustParse(t, "e1000000-0000-4000-8000-0000000000d3"), purchase, productLow, 1)

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 2})
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, productTop, got[0].ProductID)
				assert.Equal(t, productMid, got[1].ProductID)
			})
		})

		t.Run("非公開(published_atがNULL)の商品は購入済みでもランキングに出ない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				publishedProduct := mustParse(t, "f1000000-0000-4000-8000-000000000001")
				unpublishedProduct := mustParse(t, "f1000000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, publishedProduct, "10", "公開商品")
				insertUnpublishedProduct(ctx, t, drv, unpublishedProduct, "10", "非公開商品")

				purchase := mustParse(t, "f1000000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, purchase, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "f1000000-0000-4000-8000-0000000000d1"), purchase, publishedProduct, 1)
				insertDetail(ctx, t, drv, mustParse(t, "f1000000-0000-4000-8000-0000000000d2"), purchase, unpublishedProduct, 99)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productID := mustParse(t, "ad100000-0000-4000-8000-000000000001")
				purchaseID := mustParse(t, "ad100000-0000-4000-8000-0000000000f1")
				publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
				insertProduct(ctx, t, drv, productID, "10", "公開日時の商品")
				_, err := drv.Exec(ctx, "UPDATE products SET published_at = $1 WHERE id = $2", publishedAt, productID)
				require.NoError(t, err)
				insertPurchase(ctx, t, drv, purchaseID, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "ad100000-0000-4000-8000-0000000000d1"), purchaseID, productID, 1)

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
				clearSeededPurchases(ctx, t, driver.New(ctx, testDB))

				got, err := svc.ListQuantityRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)
				assert.NotNil(t, got)
				assert.Empty(t, got)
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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				cheapMany := mustParse(t, "ab100000-0000-4000-8000-000000000001")
				pricyFew := mustParse(t, "ab100000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, cheapMany, "1", "安い商品")
				insertProduct(ctx, t, drv, pricyFew, "100", "高い商品")

				pur := mustParse(t, "ab100000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, pur, now, nil)
				// 数量は安い商品が多いが、金額では高い商品が上位に来る（軸が違えば順位が変わる）。
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab100000-0000-4000-8000-0000000000d1"), pur, cheapMany, 50, "1.005")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab100000-0000-4000-8000-0000000000d2"), pur, pricyFew, 2, "100.5")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "ab200000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "対象商品")

				canceledAt := now
				live := mustParse(t, "ab200000-0000-4000-8000-0000000000f1")
				dead := mustParse(t, "ab200000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, live, now, nil)
				insertPurchase(ctx, t, drv, dead, now, &canceledAt)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab200000-0000-4000-8000-0000000000d1"), live, product, 2, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab200000-0000-4000-8000-0000000000d2"), dead, product, 90, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, "20", got[0].SalesAmount.String())
			})
		})

		t.Run("対象期間の外に注文された明細は金額に含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "ab300000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "期間商品")

				boundary := now.Add(-24 * time.Hour)
				inside := mustParse(t, "ab300000-0000-4000-8000-0000000000f1")
				outside := mustParse(t, "ab300000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, inside, boundary, nil)
				insertPurchase(ctx, t, drv, outside, boundary.Add(-time.Second), nil)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab300000-0000-4000-8000-0000000000d1"), inside, product, 3, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab300000-0000-4000-8000-0000000000d2"), outside, product, 70, "10")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				published := mustParse(t, "ab400000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, published, "10", "公開商品")
				unpublished := mustParse(t, "ab400000-0000-4000-8000-000000000002")
				insertUnpublishedProduct(ctx, t, drv, unpublished, "10", "非公開商品")

				pur := mustParse(t, "ab400000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, pur, now, nil)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab400000-0000-4000-8000-0000000000d1"), pur, published, 1, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab400000-0000-4000-8000-0000000000d2"), pur, unpublished, 99, "10")

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, published, got[0].ProductID)
			})
		})
		t.Run("上限は境界ちょうどの注文を除外し境界より前の注文を含む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "ab500000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "上限境界商品")

				boundary := now.Add(-24 * time.Hour)
				inside := mustParse(t, "ab500000-0000-4000-8000-0000000000f1")
				onBoundary := mustParse(t, "ab500000-0000-4000-8000-0000000000f2")
				insertPurchase(ctx, t, drv, inside, boundary.Add(-time.Second), nil)
				insertPurchase(ctx, t, drv, onBoundary, boundary, nil)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab500000-0000-4000-8000-0000000000d1"), inside, product, 2, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab500000-0000-4000-8000-0000000000d2"), onBoundary, product, 90, "10")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				product := mustParse(t, "ab600000-0000-4000-8000-000000000001")
				insertProduct(ctx, t, drv, product, "10", "両端境界商品")

				after := now.Add(-48 * time.Hour)
				before := now.Add(-24 * time.Hour)
				beforeRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f1")
				inRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f2")
				afterRange := mustParse(t, "ab600000-0000-4000-8000-0000000000f3")
				insertPurchase(ctx, t, drv, beforeRange, after.Add(-time.Second), nil)
				insertPurchase(ctx, t, drv, inRange, after, nil)
				insertPurchase(ctx, t, drv, afterRange, before, nil)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab600000-0000-4000-8000-0000000000d1"), beforeRange, product, 70, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab600000-0000-4000-8000-0000000000d2"), inRange, product, 4, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab600000-0000-4000-8000-0000000000d3"), afterRange, product, 80, "10")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				lowerID := mustParse(t, "ab700000-0000-4000-8000-000000000001")
				higherID := mustParse(t, "ab700000-0000-4000-8000-000000000002")
				insertProduct(ctx, t, drv, lowerID, "10", "同額商品A")
				insertProduct(ctx, t, drv, higherID, "10", "同額商品B")

				pur := mustParse(t, "ab700000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, pur, now, nil)
				// 単価と数量の組は違うが積は等しい。金額が同じときの並びだけを見る。
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab700000-0000-4000-8000-0000000000d1"), pur, lowerID, 4, "5")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab700000-0000-4000-8000-0000000000d2"), pur, higherID, 2, "10")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				top := mustParse(t, "ab800000-0000-4000-8000-000000000001")
				mid := mustParse(t, "ab800000-0000-4000-8000-000000000002")
				low := mustParse(t, "ab800000-0000-4000-8000-000000000003")
				insertProduct(ctx, t, drv, top, "10", "金額Top")
				insertProduct(ctx, t, drv, mid, "10", "金額Mid")
				insertProduct(ctx, t, drv, low, "10", "金額Low")

				pur := mustParse(t, "ab800000-0000-4000-8000-0000000000f1")
				insertPurchase(ctx, t, drv, pur, now, nil)
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab800000-0000-4000-8000-0000000000d1"), pur, top, 9, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab800000-0000-4000-8000-0000000000d2"), pur, mid, 5, "10")
				insertDetailPriced(ctx, t, drv, mustParse(t, "ab800000-0000-4000-8000-0000000000d3"), pur, low, 1, "10")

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)
				productID := mustParse(t, "ae100000-0000-4000-8000-000000000001")
				purchaseID := mustParse(t, "ae100000-0000-4000-8000-0000000000f1")
				publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
				insertProduct(ctx, t, drv, productID, "10", "公開日時の商品")
				_, err := drv.Exec(ctx, "UPDATE products SET published_at = $1 WHERE id = $2", publishedAt, productID)
				require.NoError(t, err)
				insertPurchase(ctx, t, drv, purchaseID, now, nil)
				insertDetail(ctx, t, drv, mustParse(t, "ae100000-0000-4000-8000-0000000000d1"), purchaseID, productID, 1)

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
				drv := driver.New(ctx, testDB)
				clearSeededPurchases(ctx, t, drv)

				got, err := svc.ListAmountRanking(ctx, query.RankingQueryParams{Limit: 10})
				require.NoError(t, err)

				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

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
