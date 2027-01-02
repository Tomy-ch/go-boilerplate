package purchase

import (
	"context"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/repository/coupon/couponfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象（支払い済みは code=7）。
const (
	seedUserID         = "550e8400-e29b-41d4-a716-446655440000"
	seedUnprocessedSID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
	seedPaidSID        = "4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c"
	// unknownStatusCode は、購入ステータスマスタにもドメインにも存在しない code です（seed は 1〜9）。
	unknownStatusCode = 99
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// insertPurchaseWithDetail は、FK を満たす商品・購入・明細を挿入し、購入 ID / 商品 ID を返します。
func insertPurchaseWithDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed string) (uuid.UUID, string, uuid.UUID) {
	t.Helper()
	code := "repo-code-" + seed
	purchaseID, productID := insertPricedPurchase(ctx, t, db, seed, purchasefixture.Purchase{Code: code})
	return purchaseID, code, productID
}

// insertPricedPurchase は、p に金額を入れ、ID が seed の商品 2 個の明細を付けて挿入し、購入 ID と商品 ID を返します。
func insertPricedPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed string, p purchasefixture.Purchase,
) (uuid.UUID, uuid.UUID) {
	t.Helper()
	productID := mustParse(t, seed)
	insertProductRow(ctx, t, db, productID, 20)
	p.SubtotalAmount, p.TaxAmount, p.ShippingFee, p.TotalAmount = 160000, 16000, 500, 176500
	purchaseID := purchasefixture.InsertPurchase(ctx, t, db, p)
	purchasefixture.InsertPurchaseDetail(ctx, t, db, purchasefixture.PurchaseDetail{
		PurchaseID: purchaseID, ProductID: productID, Quantity: 2, UnitPrice: decimal.FromInt(80000),
	})
	return purchaseID, productID
}

// insertPurchaseWithStatus は、ステータス集約系の検証用に status_id を明示した購入を挿入します。
// 検証対象が購入本体の列だけなので明細は伴いません。
func insertPurchaseWithStatus(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id, userID, statusID string, total int64,
) {
	t.Helper()
	purchasefixture.InsertPurchase(ctx, t, db, purchasefixture.Purchase{
		ID:             mustParse(t, id),
		UserID:         mustParse(t, userID),
		StatusID:       mustParse(t, statusID),
		SubtotalAmount: total,
		TotalAmount:    total,
		OrderedAt:      time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC),
	})
}

func Test_repository_FindByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み出した購入の行をロックしない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			id := mustParse(t, "ea000000-0000-4000-8000-000000000007")
			detail, _ := newStoredDetails(t, "d")
			insertCommittedPurchase(t, testDB, id, newStoredPurchase(t, "find-unlocked"), detail)

			outside := t.Context()
			require.NoError(t, newTxManager(t, testDB).Do(outside, func(ctx context.Context) error {
				if _, err := repo.FindByID(ctx, id); err != nil {
					return err
				}
				return tryLockPurchase(outside, testDB, id)
			}))
		})

		t.Run("購入と明細を取得し集約へ再構築する", func(t *testing.T) {
			t.Parallel()

			db, queries := observePurchaseRead(t, testDB)
			observedRepo := &repository{tracer: lt, db: db}
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				purchaseID, _, productID := insertPurchaseWithDetail(ctx, t, db, "d1000000-0000-4000-8000-000000000001")

				*queries = nil
				got, err := observedRepo.FindByID(ctx, purchaseID)
				require.NoError(t, err)
				assertPurchaseReadQueries(t, *queries)
				assert.Equal(t, purchaseID, got.ID())
				assert.Equal(t, mustParse(t, seedUnprocessedSID), got.StatusID())
				assert.Equal(t, 176500, got.TotalAmount())
				assert.Nil(t, got.PaidAt())
				require.Len(t, got.Details(), 1)
				assert.Equal(t, productID, got.Details()[0].ProductID())
				assert.Equal(t, "80000", got.Details()[0].UnitPrice().String())
				return errRollbackTx
			})
			require.ErrorIs(t, err, errRollbackTx)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindByID(ctx, mustParse(t, "ef000000-0000-4000-8000-000000000007"))

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("明細の取得だけがロック待ちで失敗すると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			id := mustParse(t, "ea000000-0000-4000-8000-000000000004")
			detail, _ := newStoredDetails(t, "a")
			insertCommittedPurchase(t, testDB, id, newStoredPurchase(t, "details-locked-1"), detail)

			err := callWhileLocked(t, testDB, func(holder context.Context) error {
				return lockDetails(holder, testDB)
			}, func(ctx context.Context) error {
				_, err := repo.FindByID(ctx, id)
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("存在しないIDの場合はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				missing, err := uuid.New()
				require.NoError(t, err)
				_, ferr := repo.FindByID(ctx, missing)
				require.ErrorIs(t, ferr, apperror.ErrNotFound)
			})
		})

		t.Run("DB行がドメイン不変条件に違反する場合はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := mustParse(t, "d2000000-0000-4000-8000-000000000001")
				insertProductRow(ctx, t, testDB, productID, 20)
				purchaseID := insertPurchaseWithEmptyCode(ctx, t, testDB)
				purchasefixture.InsertPurchaseDetail(ctx, t, testDB, purchasefixture.PurchaseDetail{
					PurchaseID: purchaseID, ProductID: productID, Quantity: 2, UnitPrice: decimal.FromInt(80000),
				})

				_, ferr := repo.FindByID(ctx, purchaseID)
				require.ErrorIs(t, ferr, apperror.ErrInternal)
			})
		})

		t.Run("明細の単価が負値の場合はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := mustParse(t, "d3000000-0000-4000-8000-000000000001")
				insertProductRow(ctx, t, testDB, productID, 20)
				purchaseID := purchasefixture.InsertPurchase(ctx, t, testDB, purchasefixture.Purchase{
					SubtotalAmount: 160000, TaxAmount: 16000, ShippingFee: 500, TotalAmount: 176500,
				})
				detailID := purchasefixture.InsertPurchaseDetail(ctx, t, testDB, purchasefixture.PurchaseDetail{
					PurchaseID: purchaseID, ProductID: productID, Quantity: 2, UnitPrice: decimal.FromInt(80000),
				})
				makeUnitPriceNegative(ctx, t, testDB, detailID)

				_, ferr := repo.FindByID(ctx, purchaseID)
				require.ErrorIs(t, ferr, apperror.ErrInternal)
			})
		})
	})
}

func Test_repository_FindDetailByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配達済みの購入の全部の項目と、IDの順の明細を返す", func(t *testing.T) {
			t.Parallel()

			db, queries := observePurchaseRead(t, testDB)
			observedRepo := &repository{tracer: lt, db: db}
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				id, couponID := mustParse(t, "ef000000-0000-4000-8000-000000000001"), mustParse(t, "ec000000-0000-4000-8000-000000000002")
				couponfixture.InsertCoupon(ctx, t, db, couponfixture.Coupon{ID: couponID})
				row := newStoredPurchase(t, "detail-delivered")
				row.StatusID = mustParse(t, seedDeliveredID)
				row.ShippedAt, row.DeliveredAt = new(row.OrderedAt.Add(3*time.Hour)), new(row.OrderedAt.Add(4*time.Hour))
				row.CouponID, row.DiscountAmount = &couponID, 77
				first, second := newStoredDetails(t, "1")
				insertStoredPurchase(ctx, t, db, id, row, second, first)

				*queries = nil
				got, err := observedRepo.FindDetailByID(ctx, id)

				require.NoError(t, err)
				assertPurchaseReadQueries(t, *queries)
				assert.Equal(t, []storedDetail{first, second}, snapshotDetails(got.Details))
				got.Details = nil
				got.OrderedAt, got.PaidAt = got.OrderedAt.UTC(), utcPtr(got.PaidAt)
				got.ShippedAt, got.DeliveredAt = utcPtr(got.ShippedAt), utcPtr(got.DeliveredAt)
				assert.Equal(t, &domainpurchase.Detail{
					ID:             id,
					Code:           "detail-delivered",
					UserID:         row.UserID,
					StatusID:       row.StatusID,
					StatusCode:     domainpurchase.StatusDelivered.Code(),
					StatusName:     "配達済み",
					SubtotalAmount: 10001,
					CouponID:       &couponID,
					DiscountAmount: 77,
					TaxAmount:      1002,
					ShippingFee:    503,
					TotalAmount:    11504,
					OrderedAt:      row.OrderedAt,
					PaidAt:         row.PaidAt,
					ShippedAt:      row.ShippedAt,
					DeliveredAt:    row.DeliveredAt,
				}, got)
				return errRollbackTx
			})
			require.ErrorIs(t, err, errRollbackTx)
		})

		t.Run("キャンセル済みの購入はキャンセル日時を返し、クーポンが無ければnilにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ef000000-0000-4000-8000-000000000002")
				row := newStoredPurchase(t, "detail-canceled")
				row.StatusID = mustParse(t, seedCanceledID)
				row.CanceledAt = new(row.OrderedAt.Add(2 * time.Hour))
				first, _ := newStoredDetails(t, "2")
				insertStoredPurchase(ctx, t, testDB, id, row, first)

				got, err := repo.FindDetailByID(ctx, id)

				require.NoError(t, err)
				assert.Equal(t, row.CanceledAt, utcPtr(got.CanceledAt))
				assert.Nil(t, got.CouponID)
			})
		})

		t.Run("購入詳細をステータス名解決済みの読み取りモデルで取得する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchaseID, _, productID := insertPurchaseWithDetail(ctx, t, testDB, "e1000000-0000-4000-8000-000000000001")

				got, err := repo.FindDetailByID(ctx, purchaseID)
				require.NoError(t, err)
				assert.Equal(t, purchaseID, got.ID)
				assert.Equal(t, mustParse(t, seedUnprocessedSID), got.StatusID)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got.StatusCode)
				assert.Equal(t, "未処理", got.StatusName)
				assert.Equal(t, 176500, got.TotalAmount)
				assert.Nil(t, got.PaidAt)
				assert.Nil(t, got.CanceledAt)
				assert.Nil(t, got.ShippedAt)
				assert.Nil(t, got.DeliveredAt)
				require.Len(t, got.Details, 1)
				assert.Equal(t, productID, got.Details[0].ProductID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindDetailByID(ctx, mustParse(t, "ef000000-0000-4000-8000-000000000007"))

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("明細の取得だけがロック待ちで失敗すると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			id := mustParse(t, "ea000000-0000-4000-8000-000000000005")
			detail, _ := newStoredDetails(t, "b")
			insertCommittedPurchase(t, testDB, id, newStoredPurchase(t, "details-locked-2"), detail)

			err := callWhileLocked(t, testDB, func(holder context.Context) error {
				return lockDetails(holder, testDB)
			}, func(ctx context.Context) error {
				_, err := repo.FindDetailByID(ctx, id)
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("明細の単価が負値なら詳細を返さずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := mustParse(t, "ef000000-0000-4000-8000-000000000008")
				insertProductRow(ctx, t, testDB, productID, 20)
				purchaseID := purchasefixture.InsertPurchase(ctx, t, testDB, purchasefixture.Purchase{
					SubtotalAmount: 160000, TaxAmount: 16000, ShippingFee: 500, TotalAmount: 176500,
				})
				detailID := purchasefixture.InsertPurchaseDetail(ctx, t, testDB, purchasefixture.PurchaseDetail{
					PurchaseID: purchaseID, ProductID: productID, Quantity: 2, UnitPrice: decimal.FromInt(80000),
				})
				makeUnitPriceNegative(ctx, t, testDB, detailID)

				got, err := repo.FindDetailByID(ctx, purchaseID)
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})

		t.Run("存在しないIDの場合はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				missing, err := uuid.New()
				require.NoError(t, err)
				_, ferr := repo.FindDetailByID(ctx, missing)
				require.ErrorIs(t, ferr, apperror.ErrNotFound)
			})
		})
	})
}

// insertPaidPurchase は、支払い済みステータス（code=7）+ paid_at セット済みの購入を挿入し、購入 ID を返します。
func insertPaidPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed string, paidAt time.Time) (uuid.UUID, string) {
	t.Helper()
	code := "repo-paid-" + seed
	purchaseID, _ := insertPricedPurchase(ctx, t, db, seed, purchasefixture.Purchase{
		Code: code, StatusID: mustParse(t, seedPaidSID), PaidAt: &paidAt,
	})
	return purchaseID, code
}

// purchasefixture は空の code を既定値に替えるので、使えません。
func insertPurchaseWithEmptyCode(ctx context.Context, t *testing.T, db driver.DatabaseDriver) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_test.insert_empty_code")).
		Omit(q.Purchase.OrderedAt, q.Purchase.DiscountAmount, q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID:             id,
			Code:           "",
			UserID:         mustParse(t, seedUserID),
			StatusID:       mustParse(t, seedUnprocessedSID),
			SubtotalAmount: 160000,
			TaxAmount:      16000,
			ShippingFee:    500,
			TotalAmount:    176500,
		}))
	return id
}

func Test_repository_LockByCode(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入の行だけを確定までロックし、明細と状態のマスタとほかの購入の行はロックしない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			id := mustParse(t, "ea000000-0000-4000-8000-000000000002")
			row := newStoredPurchase(t, "lock-held")
			first, _ := newStoredDetails(t, "3")
			insertCommittedPurchase(t, testDB, id, row, first)
			otherID := mustParse(t, "ea000000-0000-4000-8000-000000000008")
			insertCommittedPurchase(t, testDB, otherID, newStoredPurchase(t, "lock-other"))

			outside := t.Context()
			require.NoError(t, newTxManager(t, testDB).Do(outside, func(ctx context.Context) error {
				if _, err := repo.LockByCode(ctx, row.Code); err != nil {
					return err
				}
				err := testkit.TryKeyShareLock(outside, testDB, "purchases", id)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, lockNotAvailable, pgErr.Code)
				require.NoError(t, tryLockDetail(outside, testDB, first.ID))
				require.NoError(t, tryLockPurchase(outside, testDB, otherID))
				return tryLockStatus(outside, testDB, row.StatusID)
			}))

			require.NoError(t, tryLockPurchase(t.Context(), testDB, id))
		})

		t.Run("先にロックしたtxが状態を変えて確定するまで待ち、変わった後の購入を返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			row := newStoredPurchase(t, "lock-race")
			detail, _ := newStoredDetails(t, "e")
			insertCommittedPurchase(t, testDB, mustParse(t, "ea000000-0000-4000-8000-000000000003"), row, detail)

			shippedAt := row.OrderedAt.Add(2 * time.Hour)
			got := lockAfterShipped(t, testDB, repo, row.Code, shippedAt)

			assert.Equal(t, domainpurchase.StatusShipped.Code(), got.StatusCode)
			assert.Equal(t, mustParse(t, statusShippedID), got.StatusID)
			assert.Equal(t, &shippedAt, got.ShippedAt)
			assert.Equal(t, []storedDetail{detail}, got.Details)
		})

		t.Run("未処理購入を行ロックし再構築する（PaidAtはnil）", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchaseID, purchaseCode, productID := insertPurchaseWithDetail(ctx, t, testDB, "f1000000-0000-4000-8000-000000000001")

				got, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, purchaseID, got.ID())
				assert.Equal(t, mustParse(t, seedUserID), got.UserID())
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got.StatusCode())
				assert.Nil(t, got.PaidAt())
				require.Len(t, got.Details(), 1)
				assert.Equal(t, productID, got.Details()[0].ProductID())
			})
		})

		t.Run("支払い済み購入を行ロックするとPaidAtが読み取りモデルへ正しくマッピングされる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				paidAt := time.Date(2026, time.July, 24, 9, 0, 0, 0, time.UTC)
				_, purchaseCode := insertPaidPurchase(ctx, t, testDB, "f2000000-0000-4000-8000-000000000001", paidAt)

				got, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, domainpurchase.StatusPaid.Code(), got.StatusCode())
				require.NotNil(t, got.PaidAt())
				assert.Equal(t, paidAt.UTC(), got.PaidAt().UTC())
			})
		})

		t.Run("明細が複数あっても、購入行のロックと状態と明細を各1文で取得する", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			db := testkit.NewIsolatedSchema(t, "purchases", "purchase_details", "purchase_statuses").
				Open(t, logger, func(testkit.StatementRecord) {}, func(l *config.Loader) { l.Database.SlowQueryWarnThreshold = 0 })
			observedRepo := New(db, observability.NewNoopTracerFactory(t))

			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, "ea000000-0000-4000-8000-000000000007")
				row := newStoredPurchase(t, "lock-with-details")
				first, second := newStoredDetails(t, "9")
				q := query.Use(driver.Gorm(ctx, db))
				require.NoError(t, q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase_test.insert_status")).
					Omit(q.PurchaseStatus.CreatedAt, q.PurchaseStatus.UpdatedAt).
					Create(&model.PurchaseStatus{ID: row.StatusID, Name: "支払い済み", Code: statusCodeOf(t, domainpurchase.StatusPaid), SortKey: 1}))
				insertStoredPurchase(ctx, t, db, id, row, second, first)

				observed.TakeAll()
				got, err := observedRepo.LockByCode(ctx, row.Code)
				require.NoError(t, err)
				assert.Equal(t, id, got.ID())
				assert.Equal(t, domainpurchase.StatusPaid.Code(), got.StatusCode())
				assert.Equal(t, []storedDetail{first, second}, snapshotDetails(got.Details()))
				entries := observed.FilterMessage("DB query completed").All()
				require.Len(t, entries, 3)
				tableName := func(sql string) string {
					_, sources, found := strings.Cut(sql, " FROM ")
					require.True(t, found, "取得元の表が見つからない SQL: %s", sql)
					fields := strings.Fields(sources)
					require.NotEmpty(t, fields)
					return strings.Trim(fields[0], `"`)
				}
				rootSQL, _ := entries[0].ContextMap()[logging.RawQueryKey].(string)
				assert.Equal(t, model.TableNamePurchase, tableName(rootSQL))
				assert.Contains(t, rootSQL, "FOR UPDATE")
				firstRelatedSQL, _ := entries[1].ContextMap()[logging.RawQueryKey].(string)
				secondRelatedSQL, _ := entries[2].ContextMap()[logging.RawQueryKey].(string)
				assert.ElementsMatch(t,
					[]string{model.TableNamePurchaseDetail, model.TableNamePurchaseStatus},
					[]string{tableName(firstRelatedSQL), tableName(secondRelatedSQL)},
				)
				assert.NotContains(t, firstRelatedSQL+"\n"+secondRelatedSQL, `"purchases"`)
				return errRollbackTx
			})
			require.ErrorIs(t, err, errRollbackTx)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.LockByCode(ctx, "canceled")

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("明細の取得だけがロック待ちで失敗すると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			detail, _ := newStoredDetails(t, "c")
			insertCommittedPurchase(t, testDB, mustParse(t, "ea000000-0000-4000-8000-000000000006"), newStoredPurchase(t, "details-locked-3"), detail)

			err := callWhileLocked(t, testDB, func(holder context.Context) error {
				return lockDetails(holder, testDB)
			}, func(ctx context.Context) error {
				_, err := repo.LockByCode(ctx, "details-locked-3")
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("状態マスタの取得だけがロック待ちで失敗すると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			detail := storedDetail{
				ID:        mustParse(t, "ed000000-0000-4000-8001-000000000001"),
				ProductID: mustParse(t, shippableProductIDs[0]),
				Quantity:  2,
				UnitPrice: "12.34",
			}
			row := newStoredPurchase(t, "status-locked")
			id := mustParse(t, "ea000000-0000-4000-8000-00000000000b")
			insertCommittedPurchase(t, testDB, id, row, detail)

			err := callWhileLocked(t, testDB, func(holder context.Context) error {
				return driver.Gorm(driver.WithQueryName(holder, "purchase_test.lock_statuses"), testDB).Exec(lockStatusesSQL).Error
			}, func(ctx context.Context) error {
				got, err := repo.LockByCode(ctx, row.Code)
				assert.Nil(t, got)
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("購入の行のロックを取れないと、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			id := mustParse(t, "ea000000-0000-4000-8000-00000000000a")
			insertCommittedPurchase(t, testDB, id, newStoredPurchase(t, "row-locked"))

			err := callWhileLocked(t, testDB, func(holder context.Context) error {
				return tryLockPurchase(holder, testDB, id)
			}, func(ctx context.Context) error {
				_, err := repo.LockByCode(ctx, "row-locked")
				return err
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.True(t, pgerror.IsLockNotAvailable(err))
		})

		t.Run("DB行がドメイン不変条件に違反する場合はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 明細を持たない購入は、再構築できない。
				insertStoredPurchase(ctx, t, testDB, mustParse(t, "ef000000-0000-4000-8000-000000000003"), newStoredPurchase(t, "lock-broken"))

				got, err := repo.LockByCode(ctx, "lock-broken")

				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("存在しないIDの場合はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, lerr := repo.LockByCode(ctx, "repo-code-missing")
				require.ErrorIs(t, lerr, apperror.ErrNotFound)
			})
		})
	})
}

func Test_repository_UpdatePaid(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}
	now := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("支払い済みへの更新は状態とPaidAtと更新日時だけを変え、ほかの列とほかの購入は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000000")
				want := newFullStoredPurchase(ctx, t, testDB, id)
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				at := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

				require.NoError(t, repo.UpdatePaid(ctx, newTransitioned(t, id, domainpurchase.StatusPaid, at, 1)))

				want.StatusID = mustParse(t, seedPaidSID)
				want.PaidAt = new(at.Add(1 * time.Hour))
				want.UpdatedAt = readDBNow(ctx, t, testDB)
				assert.Equal(t, want, readStoredPurchase(ctx, t, testDB, id))
				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("状態のIDの取得も含めて1つの文で更新する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: lt, db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000020")
				newFullStoredPurchase(ctx, t, observed, id)
				target := newTransitioned(t, id, domainpurchase.StatusPaid, time.Now(), 1)
				queries = nil

				require.NoError(t, observedRepo.UpdatePaid(ctx, target))

				assert.Equal(t, []testkit.ObservedQuery{{Name: "purchase.update_paid", Status: "success"}}, queries)
				assert.Equal(t, mustParse(t, seedPaidSID), readStoredPurchase(ctx, t, observed, id).StatusID)
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
		})

		t.Run("対象の購入が無くてもエラーにせず、ほかの購入を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				missing := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusPaid, time.Now(), 1)

				require.NoError(t, repo.UpdatePaid(ctx, missing))

				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("status_idを支払い済みへ更新しpaid_atをセットし在庫は変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, productID := insertPurchaseWithDetail(ctx, t, testDB, "f3000000-0000-4000-8000-000000000001")

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Pay(now)
				require.NoError(t, err)
				require.NoError(t, repo.UpdatePaid(ctx, locked))

				reread, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, domainpurchase.StatusPaid.Code(), reread.StatusCode())
				require.NotNil(t, reread.PaidAt())
				assert.Equal(t, now.UTC(), reread.PaidAt().UTC())

				assert.Equal(t, 20, readProductQuantity(ctx, t, testDB, productID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			target := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusPaid, time.Now(), 1)

			require.ErrorIs(t, repo.UpdatePaid(ctx, target), apperror.ErrCanceled)
		})

		t.Run("状態のcodeをマスタから引けない場合はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000010")
				newFullStoredPurchase(ctx, t, testDB, id)
				unassignStatusCode(ctx, t, testDB, domainpurchase.StatusPaid)

				err := repo.UpdatePaid(ctx, newTransitioned(t, id, domainpurchase.StatusPaid, time.Now(), 1))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})
	})
}

func Test_repository_UpdateShipped(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}
	paidAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
	shippedAt := time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発送済みへの更新は状態とShippedAtと更新日時だけを変え、ほかの列とほかの購入は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000001")
				want := newFullStoredPurchase(ctx, t, testDB, id)
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				at := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

				require.NoError(t, repo.UpdateShipped(ctx, newTransitioned(t, id, domainpurchase.StatusShipped, at, 1)))

				want.StatusID = mustParse(t, statusShippedID)
				want.ShippedAt = new(at.Add(3 * time.Hour))
				want.UpdatedAt = readDBNow(ctx, t, testDB)
				assert.Equal(t, want, readStoredPurchase(ctx, t, testDB, id))
				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("状態のIDの取得も含めて1つの文で更新する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: lt, db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000020")
				newFullStoredPurchase(ctx, t, observed, id)
				target := newTransitioned(t, id, domainpurchase.StatusShipped, time.Now(), 1)
				queries = nil

				require.NoError(t, observedRepo.UpdateShipped(ctx, target))

				assert.Equal(t, []testkit.ObservedQuery{{Name: "purchase.update_shipped", Status: "success"}}, queries)
				assert.Equal(t, mustParse(t, statusShippedID), readStoredPurchase(ctx, t, observed, id).StatusID)
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
		})

		t.Run("対象の購入が無くてもエラーにせず、ほかの購入を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				missing := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusShipped, time.Now(), 1)

				require.NoError(t, repo.UpdateShipped(ctx, missing))

				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("status_idを発送済みへ更新しshipped_atをセットし在庫は変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, productID := insertPurchaseWithDetail(ctx, t, testDB, "f4000000-0000-4000-8000-000000000001")

				paid, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = paid.Pay(paidAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdatePaid(ctx, paid))

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Ship(shippedAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdateShipped(ctx, locked))

				reread, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, domainpurchase.StatusShipped.Code(), reread.StatusCode())
				require.NotNil(t, reread.ShippedAt())
				assert.Equal(t, shippedAt.UTC(), reread.ShippedAt().UTC())

				assert.Equal(t, 20, readProductQuantity(ctx, t, testDB, productID))
			})
		})

		t.Run("読み取りモデルにshipped_atが反映される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchaseID, purchaseCode, _ := insertPurchaseWithDetail(ctx, t, testDB, "f4000000-0000-4000-8000-000000000002")

				paid, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = paid.Pay(paidAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdatePaid(ctx, paid))

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Ship(shippedAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdateShipped(ctx, locked))

				detail, err := repo.FindDetailByID(ctx, purchaseID)
				require.NoError(t, err)
				assert.Equal(t, "発送済み", detail.StatusName)
				assert.Equal(t, domainpurchase.StatusShipped.Code(), detail.StatusCode)
				require.NotNil(t, detail.ShippedAt)
				assert.Equal(t, shippedAt.UTC(), detail.ShippedAt.UTC())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			target := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusShipped, time.Now(), 1)

			require.ErrorIs(t, repo.UpdateShipped(ctx, target), apperror.ErrCanceled)
		})

		t.Run("状態のcodeをマスタから引けない場合はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000011")
				newFullStoredPurchase(ctx, t, testDB, id)
				unassignStatusCode(ctx, t, testDB, domainpurchase.StatusShipped)

				err := repo.UpdateShipped(ctx, newTransitioned(t, id, domainpurchase.StatusShipped, time.Now(), 1))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("マスタに無いステータスコードはドメインが再構築を拒否し永続化まで届かない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, _ := insertPurchaseWithDetail(ctx, t, testDB, "f4000000-0000-4000-8000-000000000003")

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)

				require.ErrorIs(t, reconstructWithStatusCode(locked, unknownStatusCode), domainpurchase.ErrInvalidStatusID)
			})
		})
	})
}

func Test_repository_UpdateDelivered(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}
	paidAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
	shippedAt := time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC)
	deliveredAt := time.Date(2026, time.July, 28, 9, 0, 0, 0, time.UTC)

	// ship は、挿入直後の購入を支払い済み → 発送済みまで進め、配達の起点状態を作ります。
	ship := func(ctx context.Context, t *testing.T, purchaseCode string) {
		t.Helper()

		paid, err := repo.LockByCode(ctx, purchaseCode)
		require.NoError(t, err)
		_, err = paid.Pay(paidAt)
		require.NoError(t, err)
		require.NoError(t, repo.UpdatePaid(ctx, paid))

		toShip, err := repo.LockByCode(ctx, purchaseCode)
		require.NoError(t, err)
		_, err = toShip.Ship(shippedAt)
		require.NoError(t, err)
		require.NoError(t, repo.UpdateShipped(ctx, toShip))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配達済みへの更新は状態とDeliveredAtと更新日時だけを変え、ほかの列とほかの購入は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000002")
				want := newFullStoredPurchase(ctx, t, testDB, id)
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				at := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

				require.NoError(t, repo.UpdateDelivered(ctx, newTransitioned(t, id, domainpurchase.StatusDelivered, at, 1)))

				want.StatusID = mustParse(t, seedDeliveredID)
				want.DeliveredAt = new(at.Add(4 * time.Hour))
				want.UpdatedAt = readDBNow(ctx, t, testDB)
				assert.Equal(t, want, readStoredPurchase(ctx, t, testDB, id))
				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("状態のIDの取得も含めて1つの文で更新する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: lt, db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000020")
				newFullStoredPurchase(ctx, t, observed, id)
				target := newTransitioned(t, id, domainpurchase.StatusDelivered, time.Now(), 1)
				queries = nil

				require.NoError(t, observedRepo.UpdateDelivered(ctx, target))

				assert.Equal(t, []testkit.ObservedQuery{{Name: "purchase.update_delivered", Status: "success"}}, queries)
				assert.Equal(t, mustParse(t, seedDeliveredID), readStoredPurchase(ctx, t, observed, id).StatusID)
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
		})

		t.Run("対象の購入が無くてもエラーにせず、ほかの購入を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				missing := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusDelivered, time.Now(), 1)

				require.NoError(t, repo.UpdateDelivered(ctx, missing))

				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("status_idを配達済みへ更新しdelivered_atをセットし在庫は変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, productID := insertPurchaseWithDetail(ctx, t, testDB, "f5000000-0000-4000-8000-000000000001")
				ship(ctx, t, purchaseCode)

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Deliver(deliveredAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdateDelivered(ctx, locked))

				reread, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, domainpurchase.StatusDelivered.Code(), reread.StatusCode())
				require.NotNil(t, reread.DeliveredAt())
				assert.Equal(t, deliveredAt.UTC(), reread.DeliveredAt().UTC())

				assert.Equal(t, 20, readProductQuantity(ctx, t, testDB, productID))
			})
		})

		t.Run("読み取りモデルにdelivered_atが反映される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				purchaseID, purchaseCode, _ := insertPurchaseWithDetail(ctx, t, testDB, "f5000000-0000-4000-8000-000000000002")
				ship(ctx, t, purchaseCode)

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Deliver(deliveredAt)
				require.NoError(t, err)
				require.NoError(t, repo.UpdateDelivered(ctx, locked))

				detail, err := repo.FindDetailByID(ctx, purchaseID)
				require.NoError(t, err)
				assert.Equal(t, "配達済み", detail.StatusName)
				assert.Equal(t, domainpurchase.StatusDelivered.Code(), detail.StatusCode)
				require.NotNil(t, detail.DeliveredAt)
				assert.Equal(t, deliveredAt.UTC(), detail.DeliveredAt.UTC())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みのctxではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			target := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusDelivered, time.Now(), 1)

			require.ErrorIs(t, repo.UpdateDelivered(ctx, target), apperror.ErrCanceled)
		})

		t.Run("状態のcodeをマスタから引けない場合はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000012")
				newFullStoredPurchase(ctx, t, testDB, id)
				unassignStatusCode(ctx, t, testDB, domainpurchase.StatusDelivered)

				err := repo.UpdateDelivered(ctx, newTransitioned(t, id, domainpurchase.StatusDelivered, time.Now(), 1))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("マスタに無いステータスコードはドメインが再構築を拒否し永続化まで届かない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, _ := insertPurchaseWithDetail(ctx, t, testDB, "f5000000-0000-4000-8000-000000000003")

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)

				require.ErrorIs(t, reconstructWithStatusCode(locked, unknownStatusCode), domainpurchase.ErrInvalidStatusID)
			})
		})
	})
}

func Test_repository_UpdateCancelled(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	now := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセルへの更新は状態とCanceledAtと更新日時だけを変え、ほかの列とほかの購入は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000003")
				want := newFullStoredPurchase(ctx, t, testDB, id)
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				at := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)

				require.NoError(t, repo.UpdateCancelled(ctx, newTransitioned(t, id, domainpurchase.StatusCanceled, at, 1)))

				want.StatusID = mustParse(t, seedCanceledID)
				want.CanceledAt = new(at.Add(2 * time.Hour))
				want.UpdatedAt = readDBNow(ctx, t, testDB)
				assert.Equal(t, want, readStoredPurchase(ctx, t, testDB, id))
				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("状態のIDの取得も含めて1つの文で更新する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000020")
				newFullStoredPurchase(ctx, t, observed, id)
				target := newTransitioned(t, id, domainpurchase.StatusCanceled, time.Now(), 1)
				queries = nil

				require.NoError(t, observedRepo.UpdateCancelled(ctx, target))

				assert.Equal(t, []testkit.ObservedQuery{{Name: "purchase.update_canceled", Status: "success"}}, queries)
				assert.Equal(t, mustParse(t, seedCanceledID), readStoredPurchase(ctx, t, observed, id).StatusID)
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
		})

		t.Run("対象の購入が無くてもエラーにせず、ほかの購入を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bystander := insertBystander(ctx, t, testDB, mustParse(t, bystanderID))
				missing := newTransitioned(t, mustParse(t, "ee000000-0000-4000-8000-0000000000ee"), domainpurchase.StatusCanceled, time.Now(), 1)

				require.NoError(t, repo.UpdateCancelled(ctx, missing))

				assert.Equal(t, bystander, readStoredPurchase(ctx, t, testDB, mustParse(t, bystanderID)))
			})
		})

		t.Run("status_idをキャンセルへ更新しcanceled_atをセットし在庫は変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, productID := insertPurchaseWithDetail(ctx, t, testDB, "f6000000-0000-4000-8000-000000000001")

				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Cancel(now)
				require.NoError(t, err)

				require.NoError(t, repo.UpdateCancelled(ctx, locked))

				reread, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				assert.Equal(t, domainpurchase.StatusCanceled.Code(), reread.StatusCode())
				require.NotNil(t, reread.CanceledAt())
				assert.Equal(t, now, reread.CanceledAt().UTC())
				assert.Equal(t, 20, readProductQuantity(ctx, t, testDB, productID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("状態のcodeをマスタから引けない場合はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := mustParse(t, "ee000000-0000-4000-8000-000000000013")
				newFullStoredPurchase(ctx, t, testDB, id)
				unassignStatusCode(ctx, t, testDB, domainpurchase.StatusCanceled)

				err := repo.UpdateCancelled(ctx, newTransitioned(t, id, domainpurchase.StatusCanceled, time.Now(), 1))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, purchaseCode, _ := insertPurchaseWithDetail(ctx, t, testDB, "f6000000-0000-4000-8000-000000000002")
				locked, err := repo.LockByCode(ctx, purchaseCode)
				require.NoError(t, err)
				_, err = locked.Cancel(now)
				require.NoError(t, err)

				canceledCtx, cancel := context.WithCancel(ctx)
				cancel()

				require.ErrorIs(t, repo.UpdateCancelled(canceledCtx, locked), apperror.ErrCanceled)
			})
		})
	})
}

func Test_repository_FindStatusesByUserID(t *testing.T) {
	t.Parallel()

	// 購入ステータスマスタ（seed 済み）。
	const (
		seedCompletedSID = "1904bf76-7d37-4288-bc15-359d2512ac91"
		seedCanceledSID  = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
		seedShippedSID   = "5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d"
		seedDeliveredSID = "6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e"
	)

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入が取っているステータスを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := "fa000000-0000-4000-8000-000000000001"
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, userID)})
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000001", userID, seedUnprocessedSID, 100)
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000002", userID, seedShippedSID, 200)

				statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, userID))
				require.NoError(t, err)
				assert.ElementsMatch(
					t,
					[]domainpurchase.Status{domainpurchase.StatusUnprocessed, domainpurchase.StatusShipped},
					statuses,
				)
			})
		})

		t.Run("同じステータスの購入が複数あっても1件へ畳む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := "fa000000-0000-4000-8000-000000000003"
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, userID)})
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000003", userID, seedCompletedSID, 100)
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000004", userID, seedCompletedSID, 200)
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000005", userID, seedCanceledSID, 300)

				statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, userID))
				require.NoError(t, err)
				assert.ElementsMatch(
					t,
					[]domainpurchase.Status{domainpurchase.StatusCompleted, domainpurchase.StatusCanceled},
					statuses,
				)
			})
		})

		t.Run("購入を1件も持たないユーザーは空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := "fa000000-0000-4000-8000-000000000004"
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, userID)})

				statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, userID))
				require.NoError(t, err)
				assert.Empty(t, statuses)
			})
		})

		t.Run("他ユーザーの購入のステータスは含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				subject := "fa000000-0000-4000-8000-000000000005"
				other := "fa000000-0000-4000-8000-000000000006"
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, subject)})
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, other)})
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000006", subject, seedDeliveredSID, 100)
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000007", other, seedUnprocessedSID, 200)

				statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, subject))
				require.NoError(t, err)
				assert.Equal(t, []domainpurchase.Status{domainpurchase.StatusDelivered}, statuses)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステータスマスタにドメインの知らないcodeがある場合、再構築のエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID, unknownStatusID := "fa000000-0000-4000-8000-000000000007", "fb000000-0000-4000-8000-0000000000ef"
				userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: mustParse(t, userID)})
				insertUnknownStatus(ctx, t, testDB, unknownStatusID)
				insertPurchaseWithStatus(ctx, t, testDB, "fb000000-0000-4000-8000-000000000008", userID, unknownStatusID, 100)

				statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, userID))

				assert.Nil(t, statuses)
				require.ErrorIs(t, err, domainpurchase.ErrInvalidStatusID)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			statuses, err := repo.FindStatusesByUserID(ctx, mustParse(t, seedUserID))
			assert.Nil(t, statuses)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func observePurchaseRead(t *testing.T, testDB driver.DatabaseDriver) (driver.DatabaseDriver, *[]testkit.ObservedQuery) {
	t.Helper()
	testkit.HoldSuiteSerialization(t, testDB)
	var queries []testkit.ObservedQuery
	db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
	return db, &queries
}

func assertPurchaseReadQueries(t *testing.T, queries []testkit.ObservedQuery) {
	t.Helper()
	assert.Equal(t, []testkit.ObservedQuery{
		{Name: "purchase.find_with_details_by_id", Status: "success"},
		{Name: "purchase.find_with_details_by_id", Status: "success"},
	}, queries)
}

func Test_repository_loadPurchaseWithDetails(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("対象の購入と明細を計2文でID順に読み込む", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testkit.NewTestDB(t))
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			repo := &repository{db: db}
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				target := mustParse(t, "ef000000-0000-4000-8000-000000000004")
				other := mustParse(t, "ef000000-0000-4000-8000-000000000005")
				first, second := newStoredDetails(t, "4")
				otherDetail, _ := newStoredDetails(t, "5")
				insertStoredPurchase(ctx, t, db, target, newStoredPurchase(t, "details-target"), second, first)
				insertStoredPurchase(ctx, t, db, other, newStoredPurchase(t, "details-other"), otherDetail)

				queries = nil
				row, err := repo.loadPurchaseWithDetails(ctx, target)
				require.NoError(t, err)
				assert.Equal(t, target, row.ID)
				details := make([]storedDetail, len(row.Details))
				for i, detail := range row.Details {
					details[i] = storedDetail{
						ID: detail.ID, ProductID: detail.ProductID,
						Quantity: int(detail.Quantity), UnitPrice: detail.UnitPrice.String(),
					}
				}
				assert.Equal(t, []storedDetail{first, second}, details)
				assertPurchaseReadQueries(t, queries)
				return errRollbackTx
			})
			require.ErrorIs(t, err, errRollbackTx)
		})
	})
}

func Test_rowsToPurchaseDetails(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細行を購入明細の値オブジェクトへ写像する", func(t *testing.T) {
			t.Parallel()

			detailID := mustParse(t, "e2000000-0000-4000-8000-0000000000d1")
			productID := mustParse(t, "e2000000-0000-4000-8000-000000000001")
			rows := []*model.PurchaseDetail{
				{
					ID:        detailID,
					ProductID: productID,
					Quantity:  2,
					UnitPrice: decimaltestkit.MustParse(t, "800"),
				},
			}

			details, err := rowsToPurchaseDetails(rows)
			require.NoError(t, err)
			require.Len(t, details, 1)
			// 明細 ID と商品 ID は同じ uuid.UUID なので、取り違えを検出できるよう両方を固定する。
			assert.Equal(t, detailID, details[0].ID())
			assert.Equal(t, productID, details[0].ProductID())
			assert.Equal(t, 2, details[0].Quantity())
			assert.Equal(t, "800", details[0].UnitPrice().String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単価が負で再構築不能な場合はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			rows := []*model.PurchaseDetail{
				{
					ID:        mustParse(t, "e2000000-0000-4000-8000-0000000000d2"),
					ProductID: mustParse(t, "e2000000-0000-4000-8000-000000000002"),
					Quantity:  1,
					UnitPrice: decimaltestkit.MustParse(t, "-1"),
				},
			}

			_, err := rowsToPurchaseDetails(rows)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したドライバとinfra層トレーサーを保持した実装を返す", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)
			tf := observability.NewNoopTracerFactory(t)

			actual := New(testDB, tf)

			assert.Equal(t, &repository{db: testDB, tracer: tf.Infra()}, actual)
		})
	})
}
