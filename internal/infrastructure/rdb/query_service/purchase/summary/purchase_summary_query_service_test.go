package summary

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed 由来の FK 対象。
const (
	seedUserA          = "550e8400-e29b-41d4-a716-446655440000" // 集計対象の購入所有者
	seedUserB          = "a95a2dd3-2b37-4def-8041-23d2138faccc" // 別ユーザー（他人）
	seedUnprocessedSID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d" // 購入ステータス（未処理・sort_key=1）
	seedPaidSID        = "4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c" // 購入ステータス（支払い済み・sort_key=7）
	seedCanceledSID    = "e9d72547-adfe-48d9-9037-bd1f55d4158b" // 購入ステータス（キャンセル・sort_key=6）
	seedLaptopPID      = "1d137c76-aa49-4676-8997-f8d8f7bb1af2" // 商品（電子機器・ASUS Zenbook 14 OLED）
	seedTabletPID      = "d42d659d-21f9-4b5c-b05d-3130de157a94" // 商品（電子機器・Lenovo Tab P12）
	seedBookPID        = "8e897115-312b-4f20-811e-96979682c7dc" // 商品（書籍・推し、燃ゆ）
)

// テスト基準日。seed が投入する購入履歴は削除するため、実時刻から離れた固定日でよい。
var (
	testBaseDay = time.Date(2026, time.January, 25, 12, 0, 0, 0, time.UTC)
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// testWindow は、境界の指定から検証済みの対象期間を組み立てます。
func testWindow(t *testing.T, bounds timewindow.Bounds) timewindow.Window {
	t.Helper()
	w, err := timewindow.New(bounds)
	require.NoError(t, err)
	return w
}

// canceledContext は、キャンセル済みのコンテキストを返します。
func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

// clearSeededPurchases は、呼び出したトランザクション内で購入と購入明細を空にします。
// seed が投入する購入履歴が残っていると、対象ユーザーの集計件数が期待値とずれます。
// 削除はロールバックされるので、コミット済みの seed は失われません。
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

// insertPurchase は、指定ユーザー・ステータス・合計金額の購入を 1 件挿入します。
func insertPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID, statusID uuid.UUID, code string, totalAmount int64) {
	t.Helper()
	insertPurchaseAt(ctx, t, db, userID, statusID, code, totalAmount, testBaseDay, nil)
}

// insertPurchaseAt は、注文日時とキャンセル日時を指定して購入を 1 件挿入し、その ID を返します。
func insertPurchaseAt(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	userID, statusID uuid.UUID, code string, totalAmount int64, orderedAt time.Time, canceledAt *time.Time,
) uuid.UUID {
	t.Helper()
	purchaseID, err := uuid.New()
	require.NoError(t, err)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase")).
		Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID: purchaseID, Code: code, UserID: userID, StatusID: statusID,
			SubtotalAmount: totalAmount, TotalAmount: totalAmount, DiscountAmount: 0, OrderedAt: orderedAt, CanceledAt: canceledAt,
		}))
	return purchaseID
}

// insertPurchaseDetail は、指定購入に商品 1 件分の明細を挿入します。
func insertPurchaseDetail(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID, productID uuid.UUID, quantity int32, unitPrice string,
) {
	t.Helper()
	detailID, err := uuid.New()
	require.NoError(t, err)
	price, err := decimal.Parse(unitPrice)
	require.NoError(t, err)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "test.create_purchase_detail")).
		Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
		Create(&model.PurchaseDetail{ID: detailID, PurchaseID: purchaseID, ProductID: productID, Quantity: quantity, UnitPrice: price}))
}

func Test_service_SummarizeByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人の購入をステータス単位に集計しマスタの表示順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				// 表示順（sort_key）が後のステータスから挿入し、挿入順ではなくマスタ順で並ぶことを確認する。
				insertPurchase(ctx, t, testDB, userA, mustParse(t, seedPaidSID), "sm-paid-1", 300)
				insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sm-unproc-1", 150)
				insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sm-unproc-2", 250)

				got, err := svc.SummarizeByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 2)

				assert.Equal(t, mustParse(t, seedUnprocessedSID), got[0].StatusID)
				assert.Equal(t, "未処理", got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got[0].StatusCode)
				assert.Equal(t, int64(2), got[0].Count)
				assert.Equal(t, int64(400), got[0].TotalAmount)

				assert.Equal(t, mustParse(t, seedPaidSID), got[1].StatusID)
				assert.Equal(t, "支払い済み", got[1].StatusName)
				assert.Equal(t, domainpurchase.StatusPaid.Code(), got[1].StatusCode)
				assert.Equal(t, int64(1), got[1].Count)
				assert.Equal(t, int64(300), got[1].TotalAmount)
			})
		})

		t.Run("他ユーザーの購入は集計に混入しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				userB := mustParse(t, seedUserB)
				insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sm-own-1", 100)
				insertPurchase(ctx, t, testDB, userB, mustParse(t, seedUnprocessedSID), "sm-other-1", 999)
				insertPurchase(ctx, t, testDB, userB, mustParse(t, seedPaidSID), "sm-other-2", 999)

				got, err := svc.SummarizeByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, int64(1), got[0].Count)
				assert.Equal(t, int64(100), got[0].TotalAmount)
			})
		})

		t.Run("キャンセル済みの購入は集計対象から除外する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				canceledAt := testBaseDay
				insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedCanceledSID), "sm-canceled-1", 400, testBaseDay, &canceledAt)
				insertPurchase(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sm-live-1", 100)

				got, err := svc.SummarizeByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "未処理", got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got[0].StatusCode)
				assert.Equal(t, int64(1), got[0].Count)
				assert.Equal(t, int64(100), got[0].TotalAmount)
			})
		})

		t.Run("対象期間の外に注文された購入は集計しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-before", 100, testBaseDay.AddDate(0, 0, -10), nil)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-inside", 200, testBaseDay, nil)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-after", 400, testBaseDay.AddDate(0, 0, 10), nil)

				window := testWindow(t, timewindow.Bounds{
					After: ptr.To(testBaseDay.AddDate(0, 0, -1)), Before: ptr.To(testBaseDay.AddDate(0, 0, 1)),
				})
				got, err := svc.SummarizeByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, int64(1), got[0].Count)
				assert.Equal(t, int64(200), got[0].TotalAmount)
			})
		})

		t.Run("下限の瞬時ちょうどに注文された購入を含み上限の瞬時ちょうどは含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)
				upper := testBaseDay.AddDate(0, 0, 1)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-lower", 700, testBaseDay, nil)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-upper", 900, upper, nil)

				window := testWindow(t, timewindow.Bounds{After: &testBaseDay, Before: &upper})
				got, err := svc.SummarizeByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, int64(700), got[0].TotalAmount)
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-old", 100, testBaseDay.AddDate(0, 0, -10), nil)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-new", 200, testBaseDay, nil)

				window := testWindow(t, timewindow.Bounds{After: &testBaseDay})
				got, err := svc.SummarizeByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, int64(200), got[0].TotalAmount)
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-before", 300, testBaseDay.AddDate(0, 0, -1), nil)
				insertPurchaseAt(ctx, t, testDB, userA, statusID, "sm-onbound", 400, testBaseDay, nil)

				window := testWindow(t, timewindow.Bounds{Before: &testBaseDay})
				got, err := svc.SummarizeByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, int64(300), got[0].TotalAmount)
			})
		})

		t.Run("購入が1件もないユーザーは空スライスを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.SummarizeByUserID(ctx, mustParse(t, seedUserB), timewindow.Window{})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.SummarizeByUserID(canceledContext(t), mustParse(t, seedUserA), timewindow.Window{})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, got)
		})
	})
}

func Test_service_SumItemsByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細の単価と数量の積を丸めずに合計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				purchaseID := insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "si-1", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, purchaseID, mustParse(t, seedLaptopPID), 1, "800.005")
				insertPurchaseDetail(ctx, t, testDB, purchaseID, mustParse(t, seedBookPID), 3, "10.00")

				got, err := svc.SumItemsByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				// セントへ切り捨てると 830.00 になる値。丸めを挟まないことを 0.005 の残存で固定する。
				assert.Equal(t, "830.005", got.String())
			})
		})

		t.Run("他ユーザーとキャンセル済みと期間外の明細は合計に含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				userB := mustParse(t, seedUserB)
				statusID := mustParse(t, seedUnprocessedSID)
				canceledAt := testBaseDay

				target := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-target", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, target, mustParse(t, seedBookPID), 1, "10.00")

				other := insertPurchaseAt(ctx, t, testDB, userB, statusID, "si-other", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, other, mustParse(t, seedBookPID), 5, "10.00")

				canceled := insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedCanceledSID), "si-canceled", 0, testBaseDay, &canceledAt)
				insertPurchaseDetail(ctx, t, testDB, canceled, mustParse(t, seedBookPID), 7, "10.00")

				outside := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-outside", 0, testBaseDay.AddDate(0, 0, 10), nil)
				insertPurchaseDetail(ctx, t, testDB, outside, mustParse(t, seedBookPID), 9, "10.00")

				window := testWindow(t, timewindow.Bounds{
					After: ptr.To(testBaseDay.AddDate(0, 0, -1)), Before: ptr.To(testBaseDay.AddDate(0, 0, 1)),
				})
				got, err := svc.SumItemsByUserID(ctx, userA, window)
				require.NoError(t, err)
				assert.Equal(t, "10", got.String())
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降の明細だけを合計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)

				old := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-lower-old", 0, testBaseDay.AddDate(0, 0, -10), nil)
				insertPurchaseDetail(ctx, t, testDB, old, mustParse(t, seedBookPID), 9, "10.00")
				onBound := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-lower-on", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, onBound, mustParse(t, seedBookPID), 2, "10.00")

				window := testWindow(t, timewindow.Bounds{After: &testBaseDay})
				got, err := svc.SumItemsByUserID(ctx, userA, window)
				require.NoError(t, err)
				assert.Equal(t, "20", got.String())
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前の明細だけを合計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)

				before := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-upper-before", 0, testBaseDay.AddDate(0, 0, -1), nil)
				insertPurchaseDetail(ctx, t, testDB, before, mustParse(t, seedBookPID), 3, "10.00")
				onBound := insertPurchaseAt(ctx, t, testDB, userA, statusID, "si-upper-on", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, onBound, mustParse(t, seedBookPID), 8, "10.00")

				window := testWindow(t, timewindow.Bounds{Before: &testBaseDay})
				got, err := svc.SumItemsByUserID(ctx, userA, window)
				require.NoError(t, err)
				assert.Equal(t, "30", got.String())
			})
		})

		t.Run("対象の明細が無いときゼロ値を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.SumItemsByUserID(ctx, mustParse(t, seedUserB), timewindow.Window{})
				require.NoError(t, err)
				assert.True(t, got.IsZero())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.SumItemsByUserID(canceledContext(t), mustParse(t, seedUserA), timewindow.Window{})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.True(t, got.IsZero())
		})
	})
}

func Test_service_SummarizeItemsByProductByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品単位に集計しカテゴリ名を添えてマスタの表示順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)

				// 別購入に分かれた同一商品が 1 行へ合算されることも同時に固定する。
				first := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-1", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, first, mustParse(t, seedBookPID), 1, "10.00")
				insertPurchaseDetail(ctx, t, testDB, first, mustParse(t, seedLaptopPID), 1, "800.00")

				second := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-2", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, second, mustParse(t, seedLaptopPID), 2, "800.00")

				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 2)

				// 電子機器（sort_key=1）が書籍（sort_key=2）より先に並ぶ。
				assert.Equal(t, "電子機器", got[0].CategoryName)
				assert.Equal(t, mustParse(t, seedLaptopPID), got[0].ProductID)
				assert.Equal(t, "ASUS Zenbook 14 OLED", got[0].ProductName)
				assert.Equal(t, "2400", got[0].ItemsTotal.String())

				assert.Equal(t, "書籍", got[1].CategoryName)
				assert.Equal(t, "10", got[1].ItemsTotal.String())
			})
		})

		t.Run("同一カテゴリの別商品は別行として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				purchaseID := insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sp-cat", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, purchaseID, mustParse(t, seedLaptopPID), 1, "800.00")
				insertPurchaseDetail(ctx, t, testDB, purchaseID, mustParse(t, seedTabletPID), 1, "400.00")

				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, "電子機器", got[0].CategoryName)
				assert.Equal(t, "電子機器", got[1].CategoryName)
				assert.NotEqual(t, got[0].ProductID, got[1].ProductID)
			})
		})

		t.Run("他ユーザーとキャンセル済みと期間外の明細は集計しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				userB := mustParse(t, seedUserB)
				statusID := mustParse(t, seedUnprocessedSID)
				canceledAt := testBaseDay

				target := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-target", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, target, mustParse(t, seedBookPID), 1, "10.00")

				other := insertPurchaseAt(ctx, t, testDB, userB, statusID, "sp-other", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, other, mustParse(t, seedLaptopPID), 1, "800.00")

				canceled := insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedCanceledSID), "sp-canceled", 0, testBaseDay, &canceledAt)
				insertPurchaseDetail(ctx, t, testDB, canceled, mustParse(t, seedTabletPID), 1, "400.00")

				outside := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-outside", 0, testBaseDay.AddDate(0, 0, 10), nil)
				insertPurchaseDetail(ctx, t, testDB, outside, mustParse(t, seedTabletPID), 1, "400.00")

				window := testWindow(t, timewindow.Bounds{
					After: ptr.To(testBaseDay.AddDate(0, 0, -1)), Before: ptr.To(testBaseDay.AddDate(0, 0, 1)),
				})
				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(t, seedBookPID), got[0].ProductID)
			})
		})

		t.Run("非公開の商品も購入実績として集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				purchaseID := insertPurchaseAt(ctx, t, testDB, userA, mustParse(t, seedUnprocessedSID), "sp-unpub", 0, testBaseDay, nil)
				// Lenovo Tab P12 は published_at が NULL。
				insertPurchaseDetail(ctx, t, testDB, purchaseID, mustParse(t, seedTabletPID), 1, "400.00")

				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, timewindow.Window{})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(t, seedTabletPID), got[0].ProductID)
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降の明細だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)

				old := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-lower-old", 0, testBaseDay.AddDate(0, 0, -10), nil)
				insertPurchaseDetail(ctx, t, testDB, old, mustParse(t, seedBookPID), 9, "10.00")
				onBound := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-lower-on", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, onBound, mustParse(t, seedBookPID), 2, "10.00")

				window := testWindow(t, timewindow.Bounds{After: &testBaseDay})
				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "20", got[0].ItemsTotal.String())
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前の明細だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				userA := mustParse(t, seedUserA)
				statusID := mustParse(t, seedUnprocessedSID)

				before := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-upper-before", 0, testBaseDay.AddDate(0, 0, -1), nil)
				insertPurchaseDetail(ctx, t, testDB, before, mustParse(t, seedBookPID), 3, "10.00")
				onBound := insertPurchaseAt(ctx, t, testDB, userA, statusID, "sp-upper-on", 0, testBaseDay, nil)
				insertPurchaseDetail(ctx, t, testDB, onBound, mustParse(t, seedBookPID), 8, "10.00")

				window := testWindow(t, timewindow.Bounds{Before: &testBaseDay})
				got, err := svc.SummarizeItemsByProductByUserID(ctx, userA, window)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "30", got[0].ItemsTotal.String())
			})
		})

		t.Run("対象の明細が無いとき空スライスを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.SummarizeItemsByProductByUserID(ctx, mustParse(t, seedUserB), timewindow.Window{})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.SummarizeItemsByProductByUserID(canceledContext(t), mustParse(t, seedUserA), timewindow.Window{})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, got)
		})
	})
}

func Test_orderedWithin(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	after := time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)
	before := after.Add(time.Hour)
	userID, statusID := mustParse(t, seedUserA), mustParse(t, seedUnprocessedSID)
	matched := func(t *testing.T, after, before *time.Time) []string {
		t.Helper()
		var codes []string
		txm.WithinTx(func(ctx context.Context) {
			insertPurchaseAt(ctx, t, testDB, userID, statusID, "ow-early", 0, time.Date(2026, time.July, 14, 23, 59, 59, 0, time.UTC), nil)
			insertPurchaseAt(ctx, t, testDB, userID, statusID, "ow-first", 0, time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC), nil)
			insertPurchaseAt(ctx, t, testDB, userID, statusID, "ow-late", 0, time.Date(2026, time.July, 15, 1, 0, 0, 0, time.UTC), nil)
			q := daoquery.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.ordered_within")).
				Where(q.Purchase.Code.In("ow-early", "ow-first", "ow-late")).
				Where(orderedWithin(q, after, before)...).
				Order(q.Purchase.OrderedAt).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				codes = append(codes, row.Code)
			}
		})
		return codes
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方nilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"ow-early", "ow-first", "ow-late"}, matched(t, nil, nil))
		})

		t.Run("下限だけなら、下限ちょうどから後を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"ow-first", "ow-late"}, matched(t, &after, nil))
		})

		t.Run("上限だけなら、上限より前を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"ow-early", "ow-first"}, matched(t, nil, &before))
		})

		t.Run("両方あれば、その間だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"ow-first"}, matched(t, &after, &before))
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
