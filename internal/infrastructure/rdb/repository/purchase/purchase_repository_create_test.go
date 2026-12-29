package purchase

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgcount"
	"go-boilerplate/internal/observability"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type purchaseRow struct {
	ID       uuid.UUID
	Code     string
	UserID   uuid.UUID
	Subtotal int
	Tax      int
	Shipping int
	Total    int
}

// insertProductRow は、products へ 1 行挿入します。列構成を持つのはこの 1 箇所だけです。
func insertProductRow(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, name string, quantity int) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO products (id, name, description, price, quantity, stock_warning_threshold, status_id, category_id, published_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW())",
		id, name, nil, 80000, quantity, nil, seedStatusInStock, seedCategory,
	)
	require.NoError(t, err)
}

func insertPurchaseRow(ctx context.Context, t *testing.T, db driver.DBTX, row purchaseRow) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
		row.ID, row.Code, row.UserID, mustParse(t, seedUnprocessedSID), row.Subtotal, row.Tax, row.Shipping, row.Total,
	)
	require.NoError(t, err)
}

// insertPurchasableProduct は、購入の FK 対象となる商品を挿入し、その ID と在庫を返します。
func insertPurchasableProduct(ctx context.Context, t *testing.T, db driver.DBTX, seed string) (uuid.UUID, int) {
	t.Helper()
	productID := mustParse(t, seed)
	const quantity = 20
	insertProductRow(ctx, t, db, productID, "purchase-create-test-"+seed, quantity)

	return productID, quantity
}

// insertPurchaseOnly は、明細を伴わずに購入本体だけを挿入します（明細登録の単体検証で使います）。
func insertPurchaseOnly(ctx context.Context, t *testing.T, db driver.DBTX, p *domainpurchase.Purchase) {
	t.Helper()
	insertPurchaseRow(ctx, t, db, purchaseRow{
		ID:       p.ID(),
		Code:     p.Code(),
		UserID:   p.UserID(),
		Subtotal: p.SubtotalAmount(),
		Tax:      p.TaxAmount(),
		Shipping: p.ShippingFee(),
		Total:    p.TotalAmount(),
	})
}

// newPurchaseToCreate は、Create へ渡す購入集約を明細 1 件つきで組み立てます。
func newPurchaseToCreate(t *testing.T, code string, productID uuid.UUID, stock int) *domainpurchase.Purchase {
	t.Helper()

	purchaseID, err := uuid.New()
	require.NoError(t, err)
	detailID, err := uuid.New()
	require.NoError(t, err)
	price, err := money.NewPrice(decimaltestkit.MustParse(t, "800"))
	require.NoError(t, err)

	entity, err := domainpurchase.New(
		purchaseID,
		code,
		mustParse(t, seedUserID),
		[]domainpurchase.DetailInput{{ID: detailID, ProductID: productID, Quantity: 2}},
		[]domainpurchase.LockedProduct{domainpurchase.NewLockedProduct(productID, price, stock, false)},
	)
	require.NoError(t, err)

	return entity
}

// newPurchaseWithManyDetails は、商品を count 件挿入し、それぞれを 1 件の明細に持つ購入集約を組み立てます。
func newPurchaseWithManyDetails(ctx context.Context, t *testing.T, db driver.DBTX, count int) *domainpurchase.Purchase {
	t.Helper()

	inputs := make([]domainpurchase.DetailInput, count)
	locked := make([]domainpurchase.LockedProduct, count)
	for i := range count {
		productID := mustParse(t, fmt.Sprintf("f6000000-0000-4000-8000-%012d", i))
		insertProductRow(ctx, t, db, productID, fmt.Sprintf("purchase-create-many-%d", i), i+1)
		detailID := mustParse(t, fmt.Sprintf("f7000000-0000-4000-8000-%012d", i))
		price, err := money.NewPrice(decimaltestkit.MustParse(t, fmt.Sprintf("%d.25", i+1)))
		require.NoError(t, err)
		inputs[i] = domainpurchase.DetailInput{ID: detailID, ProductID: productID, Quantity: i%9 + 1}
		locked[i] = domainpurchase.NewLockedProduct(productID, price, 9, false)
	}
	entity, err := domainpurchase.New(
		mustParse(t, "f8000000-0000-4000-8000-000000000001"), "create-many", mustParse(t, seedUserID), inputs, locked,
	)
	require.NoError(t, err)

	return entity
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クーポンを使った購入の全部の列を書き、日時はDBの時刻にし、在庫は変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f4000000-0000-4000-8000-000000000011")
				couponID := mustParse(t, "ec000000-0000-4000-8000-000000000001")
				insertCoupon(ctx, t, drv, couponID)
				entity := newPurchaseToCreate(t, "create-columns", productID, stock)
				require.NoError(t, entity.ApplyCoupon(couponID, 1000))

				require.NoError(t, repo.Create(ctx, entity))

				now := readDBNow(ctx, t, drv)
				assert.Equal(t, storedPurchase{
					Code:           "create-columns",
					UserID:         mustParse(t, seedUserID),
					StatusID:       mustParse(t, seedUnprocessedSID),
					SubtotalAmount: int64(entity.SubtotalAmount()),
					TaxAmount:      int64(entity.TaxAmount()),
					ShippingFee:    int64(entity.ShippingFee()),
					TotalAmount:    int64(entity.TotalAmount()),
					OrderedAt:      now,
					CreatedAt:      now,
					UpdatedAt:      now,
					CouponID:       &couponID,
					DiscountAmount: 1000,
				}, readStoredPurchase(ctx, t, drv, entity.ID()))
				assert.Equal(t, stock, countRows(ctx, t, drv, "SELECT quantity FROM products WHERE id = $1", productID))
			})
		})

		t.Run("クーポンを使わない購入はcoupon_idをNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f4000000-0000-4000-8000-000000000012")
				entity := newPurchaseToCreate(t, "create-no-coupon", productID, stock)

				require.NoError(t, repo.Create(ctx, entity))

				got := readStoredPurchase(ctx, t, drv, entity.ID())
				assert.Nil(t, got.CouponID)
				assert.Zero(t, got.DiscountAmount)
			})
		})

		t.Run("購入本体と明細を登録し、再読込で集約として復元できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f4000000-0000-4000-8000-000000000001")
				entity := newPurchaseToCreate(t, "create-code-1", productID, stock)

				require.NoError(t, repo.Create(ctx, entity))

				reread, err := repo.FindByID(ctx, entity.ID())
				require.NoError(t, err)
				assert.Equal(t, entity.Code(), reread.Code())
				assert.Equal(t, entity.TotalAmount(), reread.TotalAmount())
				require.Len(t, reread.Details(), 1)
				assert.Equal(t, productID, reread.Details()[0].ProductID())
				assert.Equal(t, 2, reread.Details()[0].Quantity())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("状態のcodeをマスタから引けない場合はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f4000000-0000-4000-8000-000000000013")
				unassignStatusCode(ctx, t, drv, domainpurchase.StatusUnprocessed.Code())

				err := repo.Create(ctx, newPurchaseToCreate(t, "create-no-status", productID, stock))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, []string{pgerrcode.NotNullViolation, "status_id"}, []string{pgErr.Code, pgErr.ColumnName})
			})
		})

		t.Run("明細の途中で失敗すると購入も先の明細も残らない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var purchaseID uuid.UUID
			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				drv := driver.New(ctx, observed)
				entity := newPurchaseWithManyDetails(ctx, t, drv, 1001)
				purchaseID = entity.ID()
				// 明細の 2 つ目の INSERT だけを、外部キー違反で失敗させる。
				_, derr := drv.Exec(ctx, "DELETE FROM products WHERE id = $1", entity.Details()[1000].ProductID())
				require.NoError(t, derr)
				queries = nil

				if cerr := observedRepo.Create(ctx, entity); cerr != nil {
					return cerr
				}
				return errRollbackTx
			})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "purchase.create", Status: "success"},
				{Name: "purchase.create_details", Status: "success"},
				{Name: "purchase.create_details", Status: "error", ErrorClass: "constraint"},
			}, queries)
			drv := driver.New(t.Context(), testDB)
			assert.Zero(t, countRows(t.Context(), t, drv, "SELECT COUNT(*) FROM purchases WHERE id = $1", purchaseID))
			assert.Zero(t, countRows(t.Context(), t, drv, "SELECT COUNT(*) FROM purchase_details WHERE purchase_id = $1", purchaseID))
		})

		t.Run("同じ購入コードを二重に登録すると衝突として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f4000000-0000-4000-8000-000000000002")
				require.NoError(t, repo.Create(ctx, newPurchaseToCreate(t, "create-code-dup", productID, stock)))

				// 同じ code を持つ別の購入。二重登録はここで初めて失敗する。
				err := repo.Create(ctx, newPurchaseToCreate(t, "create-code-dup", productID, stock))

				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := repo.Create(ctx, newPurchaseToCreate(
				t, "create-code-canceled", mustParse(t, "f4000000-0000-4000-8000-000000000003"), 20,
			))

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_insertDetails(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数量がint32の上限なら、その値で登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				id := mustParse(t, "ef000000-0000-4000-8000-000000000005")
				entity := newTransitioned(t, id, domainpurchase.StatusPaid, time.Now(), math.MaxInt32)
				insertPurchaseOnly(ctx, t, drv, entity)

				require.NoError(t, repo.insertDetails(ctx, entity))

				assert.Equal(t, math.MaxInt32, countRows(ctx, t, drv, "SELECT quantity FROM purchase_details WHERE purchase_id = $1", entity.ID()))
			})
		})

		t.Run("集約が保持する明細を購入行へ紐づけて登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f5000000-0000-4000-8000-000000000001")
				entity := newPurchaseToCreate(t, "insert-details-code", productID, stock)
				// 購入本体だけを先に入れ、明細の登録は insertDetails 単体で行う。
				insertPurchaseOnly(ctx, t, drv, entity)

				require.NoError(t, repo.insertDetails(ctx, entity))

				var (
					detailID, purchaseID, gotProductID uuid.UUID
					quantity                           int
					unitPrice                          string
					createdAt, updatedAt               time.Time
				)
				require.NoError(t, drv.QueryRow(ctx,
					"SELECT id, purchase_id, product_id, quantity, unit_price::text, created_at, updated_at "+
						"FROM purchase_details WHERE purchase_id = $1",
					entity.ID(),
				).Scan(&detailID, &purchaseID, &gotProductID, &quantity, &unitPrice, &createdAt, &updatedAt))
				assert.Equal(t, entity.Details()[0].ID(), detailID)
				assert.Equal(t, entity.ID(), purchaseID)
				assert.Equal(t, productID, gotProductID)
				assert.Equal(t, 2, quantity)
				assert.Equal(t, "800", unitPrice)
				now := readDBNow(ctx, t, drv)
				assert.True(t, now.Equal(createdAt))
				assert.True(t, now.Equal(updatedAt))
			})
		})

		t.Run("明細を1000件ごとに1つの文で登録し、明細が無ければ文を送らない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			counter := pgcount.Start(t)
			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) }, counter.Route)
			observedRepo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: observed}

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				drv := driver.New(ctx, observed)
				entity := newPurchaseWithManyDetails(ctx, t, drv, 2001)
				insertPurchaseOnly(ctx, t, drv, entity)
				queries = nil
				counter.Reset()

				require.NoError(t, observedRepo.insertDetails(ctx, &domainpurchase.Purchase{}))
				assert.Empty(t, queries)
				require.NoError(t, observedRepo.insertDetails(ctx, entity))

				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "purchase.create_details", Status: "success"},
					{Name: "purchase.create_details", Status: "success"},
					{Name: "purchase.create_details", Status: "success"},
				}, queries)
				assert.Equal(t, []int{5000, 5000, 5}, counter.Snapshot().Binds)
				got, err := observedRepo.findDetails(ctx, entity.ID())
				require.NoError(t, err)
				require.Len(t, got, 2001)
				for i, want := range entity.Details() {
					assert.Equal(t, want.ID(), got[i].ID())
					assert.Equal(t, want.ProductID(), got[i].ProductID())
					assert.Equal(t, want.Quantity(), got[i].Quantity())
					assert.Equal(t, want.UnitPrice().Decimal().String(), got[i].UnitPrice().Decimal().String())
				}
				return errRollbackTx
			})

			require.ErrorIs(t, err, errRollbackTx)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数量がint32に収まらない場合はErrOverflowを返す", func(t *testing.T) {
			t.Parallel()

			id := mustParse(t, "ef000000-0000-4000-8000-000000000006")
			entity := newTransitioned(t, id, domainpurchase.StatusPaid, time.Now(), math.MaxInt32+1)

			require.ErrorIs(t, repo.insertDetails(t.Context(), entity), safecast.ErrOverflow)
		})

		t.Run("購入行が存在しない明細は外部キー違反として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f5000000-0000-4000-8000-000000000002")
				orphan := newPurchaseToCreate(t, "insert-details-orphan", productID, stock)

				// 購入本体を登録せずに明細だけ入れる。
				err := repo.insertDetails(ctx, orphan)

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("同じ明細IDを二重に登録すると衝突として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID, stock := insertPurchasableProduct(ctx, t, drv, "f5000000-0000-4000-8000-000000000003")
				entity := newPurchaseToCreate(t, "insert-details-dup", productID, stock)
				require.NoError(t, repo.Create(ctx, entity))

				err := repo.insertDetails(ctx, entity)

				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})
	})
}
