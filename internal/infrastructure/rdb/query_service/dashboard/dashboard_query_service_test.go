package dashboard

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
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象（purchases の user_id / status_id）。
const (
	seedUserID         = "550e8400-e29b-41d4-a716-446655440000"
	seedUnprocessedSID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
	seedCompletedSID   = "1904bf76-7d37-4288-bc15-359d2512ac91"
	seedCanceledSID    = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
)

// testLoc は、テストが組み立てる集計対象期間の境界を表すロケーションです。期間の解決自体は usecase 層の
// 責務なので、ここでは解決済みの境界を作るためだけに用います。
var testLoc = time.FixedZone("Asia/Tokyo", 9*60*60)

// fixedNow は、テストが投入する購入の注文日時です。testLoc の暦日で 2026-07-15 に落ちる時刻を UTC で保持し、
// todayWindow が組み立てる区間に必ず含まれるようにします。
var fixedNow = time.Date(2026, time.July, 15, 12, 0, 0, 0, testLoc).UTC()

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

func newService(t *testing.T, db driver.DatabaseDriver) *service {
	t.Helper()
	return &service{
		db:     db,
		tracer: observability.NewMockInfraLayerTracer(t),
	}
}

// clearSeededPurchases は、呼び出したトランザクション内で購入と購入明細を空にします。
// 売上集計は購入テーブル全体を期間で切って集計するため、seed が投入する購入履歴が期間に入ると
// 金額と件数の期待値が崩れます。削除はロールバックされるので、コミット済みの seed は失われません。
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

// insertPurchase は、集計対象となる購入を注文日時・合計金額・ステータス・キャンセル日時（nil 可）指定で挿入します。
func insertPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	id uuid.UUID, orderedAt time.Time, totalAmount int64, statusID string, canceledAt *time.Time,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase")).
		Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID: id, Code: "dash-" + id.String(), UserID: mustParse(t, seedUserID), StatusID: mustParse(t, statusID),
			SubtotalAmount: totalAmount, TotalAmount: totalAmount, DiscountAmount: 0, OrderedAt: orderedAt, CanceledAt: canceledAt,
		}))
}

// todayWindow は、fixedNow が属する暦日 1 日分（testLoc 基準）を表す集計対象期間を返します。
// 相対指定の解決は呼び出し側の責務なので、ここでは境界の瞬時を直接組み立てます。
func todayWindow(t *testing.T) timewindow.Window {
	t.Helper()
	start := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
	end := start.AddDate(0, 0, 1)
	w, err := timewindow.New(timewindow.Bounds{After: &start, Before: &end})
	require.NoError(t, err)
	return w
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したドライバとinfra層トレーサーを保持した実装を返す", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)
			tf := observability.NewNoopTracerFactory(t)

			expected := &service{
				db:     testDB,
				tracer: tf.Infra(),
			}
			actual := New(testDB, tf)

			assert.Equal(t, expected, actual)
		})
	})
}

func Test_service_SummarizeSales(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := newService(t, testDB)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間内の購入の合計金額と件数を返し未払いも含める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				insertPurchase(ctx, t, testDB, mustParse(t, "b1000000-0000-4000-8000-000000000001"),
					fixedNow, 1500, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b1000000-0000-4000-8000-000000000002"),
					fixedNow, 2500, seedCompletedSID, nil)

				got, err := svc.SummarizeSales(ctx, todayWindow(t))
				require.NoError(t, err)

				assert.Equal(t, int64(4000), got.Amount)
				assert.Equal(t, int64(2), got.Count)
			})
		})

		t.Run("キャンセル済みの購入は合計金額と件数の双方から除外する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				canceledAt := fixedNow
				insertPurchase(ctx, t, testDB, mustParse(t, "b2000000-0000-4000-8000-000000000001"),
					fixedNow, 1000, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b2000000-0000-4000-8000-000000000002"),
					fixedNow, 9999, seedCanceledSID, &canceledAt)

				got, err := svc.SummarizeSales(ctx, todayWindow(t))
				require.NoError(t, err)

				assert.Equal(t, int64(1000), got.Amount)
				assert.Equal(t, int64(1), got.Count)
			})
		})

		t.Run("期間の下限は境界時刻を含み上限は含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				startOfToday := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b3000000-0000-4000-8000-000000000001"),
					startOfToday, 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b3000000-0000-4000-8000-000000000002"),
					startOfToday.AddDate(0, 0, 1), 200, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b3000000-0000-4000-8000-000000000003"),
					startOfToday.Add(-time.Nanosecond), 400, seedUnprocessedSID, nil)

				got, err := svc.SummarizeSales(ctx, todayWindow(t))
				require.NoError(t, err)

				assert.Equal(t, int64(100), got.Amount)
				assert.Equal(t, int64(1), got.Count)
			})
		})

		t.Run("両端を指定した場合はその半開区間の購入だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				from := time.Date(2026, time.June, 1, 0, 0, 0, 0, testLoc)
				to := time.Date(2026, time.June, 3, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b4000000-0000-4000-8000-000000000001"),
					from, 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b4000000-0000-4000-8000-000000000002"),
					to.Add(23*time.Hour), 200, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b4000000-0000-4000-8000-000000000003"),
					to.AddDate(0, 0, 1), 400, seedUnprocessedSID, nil)

				end := to.AddDate(0, 0, 1)
				window, werr := timewindow.New(timewindow.Bounds{After: &from, Before: &end})
				require.NoError(t, werr)
				got, err := svc.SummarizeSales(ctx, window)
				require.NoError(t, err)

				assert.Equal(t, int64(300), got.Amount)
				assert.Equal(t, int64(2), got.Count)
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				boundary := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b5000000-0000-4000-8000-000000000001"),
					boundary, 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b5000000-0000-4000-8000-000000000002"),
					boundary.Add(-time.Nanosecond), 400, seedUnprocessedSID, nil)

				window, werr := timewindow.New(timewindow.Bounds{After: &boundary})
				require.NoError(t, werr)
				got, err := svc.SummarizeSales(ctx, window)
				require.NoError(t, err)

				assert.Equal(t, int64(100), got.Amount)
				assert.Equal(t, int64(1), got.Count)
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				boundary := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b6000000-0000-4000-8000-000000000001"),
					boundary.Add(-time.Nanosecond), 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b6000000-0000-4000-8000-000000000002"),
					boundary, 400, seedUnprocessedSID, nil)

				// 下限側と対称であることを固定する。片側の述語だけが壊れてもここが赤くなる。
				window, werr := timewindow.New(timewindow.Bounds{Before: &boundary})
				require.NoError(t, werr)
				got, err := svc.SummarizeSales(ctx, window)
				require.NoError(t, err)

				assert.Equal(t, int64(100), got.Amount)
				assert.Equal(t, int64(1), got.Count)
			})
		})

		t.Run("境界を持たない対象期間はすべての購入を集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				base := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b7000000-0000-4000-8000-000000000001"),
					base.AddDate(-1, 0, 0), 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b7000000-0000-4000-8000-000000000002"),
					base.AddDate(1, 0, 0), 200, seedUnprocessedSID, nil)

				got, err := svc.SummarizeSales(ctx, timewindow.Window{})
				require.NoError(t, err)

				assert.Equal(t, int64(300), got.Amount)
				assert.Equal(t, int64(2), got.Count)
			})
		})

		t.Run("期間内の購入が無い場合はゼロ値を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.SummarizeSales(ctx, todayWindow(t))
				require.NoError(t, err)

				assert.Zero(t, got.Amount)
				assert.Zero(t, got.Count)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.SummarizeSales(canceledContext(t), todayWindow(t))
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Zero(t, got.Amount)
		})
	})
}

func Test_service_CountPurchasesByStatus(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := newService(t, testDB)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステータス単位に件数を集計し表示順の昇順で名称と共に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				// 表示順は 未処理(1) < 完了(5) のため、挿入順と逆になる。
				insertPurchase(ctx, t, testDB, mustParse(t, "c1000000-0000-4000-8000-000000000001"),
					fixedNow, 100, seedCompletedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "c1000000-0000-4000-8000-000000000002"),
					fixedNow, 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "c1000000-0000-4000-8000-000000000003"),
					fixedNow, 100, seedUnprocessedSID, nil)

				got, err := svc.CountPurchasesByStatus(ctx, todayWindow(t))
				require.NoError(t, err)

				require.Len(t, got, 2)
				assert.Equal(t, mustParse(t, seedUnprocessedSID), got[0].StatusID)
				assert.Equal(t, "未処理", got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got[0].StatusCode)
				assert.Equal(t, int64(2), got[0].Count)
				assert.Equal(t, mustParse(t, seedCompletedSID), got[1].StatusID)
				assert.Equal(t, "完了", got[1].StatusName)
				assert.Equal(t, domainpurchase.StatusCompleted.Code(), got[1].StatusCode)
				assert.Equal(t, int64(1), got[1].Count)
			})
		})

		t.Run("キャンセル済みの購入も1ステータスとして内訳に含める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				canceledAt := fixedNow
				insertPurchase(ctx, t, testDB, mustParse(t, "c2000000-0000-4000-8000-000000000001"),
					fixedNow, 100, seedCanceledSID, &canceledAt)

				got, err := svc.CountPurchasesByStatus(ctx, todayWindow(t))
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, mustParse(t, seedCanceledSID), got[0].StatusID)
				assert.Equal(t, "キャンセル", got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusCanceled.Code(), got[0].StatusCode)
				assert.Equal(t, int64(1), got[0].Count)
			})
		})

		t.Run("期間外に注文された購入は集計から除外する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				insertPurchase(ctx, t, testDB, mustParse(t, "c3000000-0000-4000-8000-000000000001"),
					fixedNow.AddDate(0, 0, -1), 100, seedUnprocessedSID, nil)

				got, err := svc.CountPurchasesByStatus(ctx, todayWindow(t))
				require.NoError(t, err)

				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				boundary := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b8000000-0000-4000-8000-000000000001"),
					boundary, 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b8000000-0000-4000-8000-000000000002"),
					boundary.Add(-time.Nanosecond), 400, seedUnprocessedSID, nil)

				window, werr := timewindow.New(timewindow.Bounds{After: &boundary})
				require.NoError(t, werr)
				got, err := svc.CountPurchasesByStatus(ctx, window)
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(1), got[0].Count)
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前だけを集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				boundary := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "b9000000-0000-4000-8000-000000000001"),
					boundary.Add(-time.Nanosecond), 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "b9000000-0000-4000-8000-000000000002"),
					boundary, 400, seedUnprocessedSID, nil)

				window, werr := timewindow.New(timewindow.Bounds{Before: &boundary})
				require.NoError(t, werr)
				got, err := svc.CountPurchasesByStatus(ctx, window)
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(1), got[0].Count)
			})
		})

		t.Run("境界を持たない対象期間はすべての購入を集計する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)
				base := time.Date(2026, time.July, 15, 0, 0, 0, 0, testLoc)
				insertPurchase(ctx, t, testDB, mustParse(t, "ba000000-0000-4000-8000-000000000001"),
					base.AddDate(-1, 0, 0), 100, seedUnprocessedSID, nil)
				insertPurchase(ctx, t, testDB, mustParse(t, "ba000000-0000-4000-8000-000000000002"),
					base.AddDate(1, 0, 0), 200, seedUnprocessedSID, nil)

				got, err := svc.CountPurchasesByStatus(ctx, timewindow.Window{})
				require.NoError(t, err)

				require.Len(t, got, 1)
				assert.Equal(t, int64(2), got[0].Count)
			})
		})

		t.Run("期間内の購入が無い場合は空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearSeededPurchases(ctx, t, testDB)

				got, err := svc.CountPurchasesByStatus(ctx, todayWindow(t))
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

			got, err := svc.CountPurchasesByStatus(canceledContext(t), todayWindow(t))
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
	early := mustParse(t, "bb000000-0000-4000-8000-000000000001")
	first := mustParse(t, "bb000000-0000-4000-8000-000000000002")
	late := mustParse(t, "bb000000-0000-4000-8000-000000000003")
	matched := func(t *testing.T, after, before *time.Time) []uuid.UUID {
		t.Helper()
		var ids []uuid.UUID
		txm.WithinTx(func(ctx context.Context) {
			insertPurchase(ctx, t, testDB, early, time.Date(2026, time.July, 14, 23, 59, 59, 0, time.UTC), 1, seedUnprocessedSID, nil)
			insertPurchase(ctx, t, testDB, first, time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC), 1, seedUnprocessedSID, nil)
			insertPurchase(ctx, t, testDB, late, time.Date(2026, time.July, 15, 1, 0, 0, 0, time.UTC), 1, seedUnprocessedSID, nil)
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
