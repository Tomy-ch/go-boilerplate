package product

import (
	"context"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/cart/cartfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/coupon/couponfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgcount"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/command"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedCategory は、商品とクーポンの適用範囲が指す既存 seed のカテゴリです。
const seedCategory = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"

const seedPrefecture = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"

// insertBatchSize は、1 つの INSERT で送る行の数です。引数の数が PostgreSQL の上限の 65,535 個を超えないようにします。
const insertBatchSize = 1000

var errRollback = xerrors.New("roll back the verification rows")

func insertRecipientUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, deleted bool) {
	t.Helper()
	u := userfixture.User{ID: id}
	if deleted {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		u.DeletedAt = &now
	}
	userfixture.InsertUser(ctx, t, db, u)
}

// insertCartWithItem は、対象商品の明細を 1 件持つカートを挿入します。owner が nil ならゲストのカートです。
func insertCartWithItem(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID, productID uuid.UUID, owner *uuid.UUID,
) {
	t.Helper()
	cartfixture.InsertCart(ctx, t, db, cartfixture.Cart{ID: cartID, UserID: owner})
	insertCartItem(ctx, t, db, cartID, productID)
}

func setCartExpiry(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID uuid.UUID, expiresAt time.Time) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	result, err := q.Cart.WithContext(driver.WithQueryName(ctx, "coupon.test_set_cart_expiry")).
		Where(q.Cart.ID.Eq(cartID)).
		UpdateSimple(q.Cart.ExpiresAt.Value(expiresAt))
	require.NoError(t, err)
	require.Equal(t, int64(1), result.RowsAffected)
}

// deleteCommittedRows は、コミット済みの検証用の行を、deletes の順に削除します。
// 本体の期限が切れていても削除できるよう、期限は独立に取ります。
func deleteCommittedRows(ctx context.Context, t *testing.T, deletes ...func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	var failures error
	for _, del := range deletes {
		failures = xerrors.Join(failures, del(ctx))
	}
	require.NoError(t, failures)
}

// commitDiscontinuedProduct は、廃番対象となる商品をコミットし、テストの終わりに消します。
// 呼び出し側が先に testkit.HoldSuiteSerialization を呼んでおきます。
func commitDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		deleteCommittedRows(ctx, t, func(ctx context.Context) error {
			q := query.Use(driver.Gorm(ctx, db))
			_, err := q.Product.WithContext(driver.WithQueryName(ctx, "coupon.test_delete_product")).
				Where(q.Product.ID.Eq(id)).Delete()
			return err
		})
	})
	insertDiscontinuedProduct(ctx, t, db, id)
}

// commitRecipientCart は、確定済みユーザーの空のカートをコミットし、テストの終わりに消します。
// 明細が参照する商品より先に消えるよう、commitDiscontinuedProduct の後に呼びます。
func commitRecipientCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID, cartID uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		deleteCommittedRows(
			ctx, t,
			func(ctx context.Context) error {
				q := query.Use(driver.Gorm(ctx, db))
				_, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_delete_coupons")).
					Where(q.Coupon.UserID.Eq(userID)).Delete()
				return err
			},
			func(ctx context.Context) error {
				q := query.Use(driver.Gorm(ctx, db))
				_, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "coupon.test_delete_cart_items")).
					Where(q.CartItem.CartID.Eq(cartID)).Delete()
				return err
			},
			func(ctx context.Context) error {
				q := query.Use(driver.Gorm(ctx, db))
				_, err := q.Cart.WithContext(driver.WithQueryName(ctx, "coupon.test_delete_cart")).
					Where(q.Cart.ID.Eq(cartID)).Delete()
				return err
			},
			func(ctx context.Context) error {
				q := query.Use(driver.Gorm(ctx, db))
				_, err := q.User.WithContext(driver.WithQueryName(ctx, "coupon.test_delete_user")).
					Where(q.User.ID.Eq(userID)).Delete()
				return err
			},
		)
	})
	insertRecipientUser(ctx, t, db, userID, false)
	cartfixture.InsertCart(ctx, t, db, cartfixture.Cart{ID: cartID, UserID: &userID})
}

func insertCartItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID, productID uuid.UUID) {
	t.Helper()
	cartfixture.InsertCartItem(ctx, t, db, cartfixture.CartItem{
		ID: uuidtestkit.NewTestFromSalt(t, "item_of_"+cartID.String()), CartID: cartID, ProductID: productID,
	})
}

// insertRecipientsWithItem は、対象商品の明細を 1 件持つカートの所有者を count 人挿入し、その ID を返します。
func insertRecipientsWithItem(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, productID uuid.UUID, count int,
) []uuid.UUID {
	t.Helper()
	prefectureID, err := uuid.Parse(seedPrefecture)
	require.NoError(t, err)
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)

	ids := make([]uuid.UUID, count)
	users, carts, items := make([]*model.User, count), make([]*model.Cart, count), make([]*model.CartItem, count)
	for i := range ids {
		id, err := uuid.New()
		require.NoError(t, err)
		cartID, err := uuid.New()
		require.NoError(t, err)
		itemID, err := uuid.New()
		require.NoError(t, err)
		ids[i] = id
		users[i] = &model.User{
			ID: id, FirstName: "Recipient", LastName: "User", Email: "recipient-" + id.String() + "@example.com",
			Phone: "0000000000", PrefectureID: prefectureID, City: "City", Street: "Street", PostalCode: "000-0000",
		}
		carts[i] = &model.Cart{ID: cartID, UserID: &id, ExpiresAt: now.Add(24 * time.Hour)}
		items[i] = &model.CartItem{ID: itemID, CartID: cartID, ProductID: productID, Quantity: 1}
	}

	q := query.Use(driver.Gorm(ctx, db))
	for batch := range slices.Chunk(users, insertBatchSize) {
		require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "coupon.test_insert_users")).
			Omit(q.User.CreatedAt, q.User.UpdatedAt).
			Create(batch...))
	}
	for batch := range slices.Chunk(carts, insertBatchSize) {
		require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "coupon.test_insert_carts")).
			Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
			Create(batch...))
	}
	for batch := range slices.Chunk(items, insertBatchSize) {
		require.NoError(t, q.CartItem.WithContext(driver.WithQueryName(ctx, "coupon.test_insert_cart_items")).
			Omit(q.CartItem.AddedAt, q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
			Create(batch...))
	}

	return ids
}

func insertDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{ID: id, Price: decimal.FromInt(100), Quantity: 10})
}

func findScopedCoupons(ctx context.Context, t *testing.T, db driver.DatabaseDriver, categoryID uuid.UUID) []*model.Coupon {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_find_scoped")).
		Where(q.Coupon.ScopeTargetID.Eq(categoryID)).
		Find()
	require.NoError(t, err)

	return rows
}

func findCouponsOfUsers(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userIDs ...uuid.UUID) []*model.Coupon {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_find_of_users")).
		Where(q.Coupon.UserID.In(userIDs...)).
		Find()
	require.NoError(t, err)

	return rows
}

func takeCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) model.Coupon {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_take")).Where(q.Coupon.ID.Eq(id)).Take()
	require.NoError(t, err)

	return *row
}

func ownersOf(coupons []*model.Coupon) []uuid.UUID {
	owners := make([]uuid.UUID, len(coupons))
	for i, c := range coupons {
		owners[i] = c.UserID
	}

	return owners
}

// withinRolledBackTx は、db の新しいトランザクションの中で fn を実行し、最後に巻き戻します。
// ctx には、トランザクションを含まないものを渡してください。
func withinRolledBackTx(ctx context.Context, t *testing.T, db driver.DatabaseDriver, fn func(ctx context.Context)) {
	t.Helper()

	manager := driver.NewTransactionManager(db,
		config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper())
	err := manager.Do(ctx, func(ctx context.Context) error {
		fn(ctx)
		return errRollback
	})
	require.ErrorIs(t, err, errRollback)
}

// newIssueParams は、既定の発行条件（定率 10% / カテゴリ限定 / 30 日有効）を組み立てます。
func newIssueParams(t *testing.T, productID uuid.UUID) command.IssueDiscontinuationCouponsParams {
	t.Helper()
	discount, err := coupon.NewRateDiscount(decimaltestkit.MustParse(t, "0.10"))
	require.NoError(t, err)

	categoryID, err := uuid.Parse(seedCategory)
	require.NoError(t, err)
	scope, err := coupon.NewCategoryScope(categoryID)
	require.NoError(t, err)

	// timestamptz はマイクロ秒までしか保たないため、往復で一致させるにはそこへ丸めて渡す。
	issuedAt := time.Now().Truncate(time.Microsecond)

	return command.IssueDiscontinuationCouponsParams{
		ProductID: productID,
		Scope:     scope,
		Discount:  discount,
		ExpiresAt: issuedAt.Add(30 * 24 * time.Hour),
		IssuedAt:  issuedAt,
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したコマンドサービス実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			svc, ok := New(testDB, observability.NewNoopTracerFactory(t)).(*commandService)
			require.True(t, ok)
			assert.Equal(t, testDB, svc.db)
			assert.NotNil(t, svc.tracer)
		})
	})
}

func Test_commandService_IssueDiscontinuationCoupons(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &commandService{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	// findOutsideTx は、試験のトランザクションの外から見えるクーポンを返します。
	findOutsideTx := func(t *testing.T, userIDs ...uuid.UUID) []*model.Coupon {
		t.Helper()

		return findCouponsOfUsers(t.Context(), t, testDB, userIDs...)
	}

	requireOnePerRecipient := func(ctx context.Context, t *testing.T, productID uuid.UUID, count int) {
		t.Helper()
		insertDiscontinuedProduct(ctx, t, testDB, productID)
		recipients := insertRecipientsWithItem(ctx, t, testDB, productID, count)
		params := newIssueParams(t, productID)
		existing := couponfixture.InsertCoupon(ctx, t, testDB, couponfixture.Coupon{
			UserID: recipients[0], DiscountValue: decimal.FromInt(100), ScopeKind: 2, ScopeTargetID: params.Scope.TargetID(),
			ExpiresAt: params.ExpiresAt, IssuedAt: params.IssuedAt,
		})
		before := takeCoupon(ctx, t, testDB, existing)

		got, err := svc.IssueDiscontinuationCoupons(ctx, params)

		require.NoError(t, err)
		assert.Equal(t, command.IssueDiscontinuationCouponsResult{
			AffectedCartCount: int64(count), AffectedUserCount: int64(count), IssuedCouponCount: int64(count),
		}, got)
		q := query.Use(driver.Gorm(ctx, testDB))
		issued, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_find_issued")).
			Where(q.Coupon.UserID.In(recipients...), q.Coupon.ID.Neq(existing)).
			Find()
		require.NoError(t, err)
		assert.ElementsMatch(t, recipients, ownersOf(issued))
		assert.Equal(t, before, takeCoupon(ctx, t, testDB, existing))
		assert.Empty(t, findOutsideTx(t, recipients...))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3人へ発行すると、1人1枚ずつ増え、前からあるクーポンは変わらず、確定する前は外から見えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				requireOnePerRecipient(ctx, t, uuidtestkit.NewTestFromSalt(t, "cs_three_product"), 3)
			})
		})

		t.Run("8,192人へ発行しても、1人1枚ずつ増え、前からあるクーポンは変わらず、確定する前は外から見えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				requireOnePerRecipient(ctx, t, uuidtestkit.NewTestFromSalt(t, "cs_many_product"), 8192)
			})
		})

		t.Run("上限つきの定率の値引きは、上限も保存する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_capped_product")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				recipients := insertRecipientsWithItem(ctx, t, testDB, productID, 1)
				params := newIssueParams(t, productID)
				capped, err := params.Discount.WithMaxAmount(500)
				require.NoError(t, err)
				params.Discount = capped

				_, err = svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				q := query.Use(driver.Gorm(ctx, testDB))
				issued, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.test_take_of_user")).
					Where(q.Coupon.UserID.Eq(recipients[0])).
					Take()
				require.NoError(t, err)
				assert.Equal(t, capped.MaxAmount(), issued.DiscountMaxAmount)
			})
		})

		t.Run("受給者が1人・3人・8,192人のどれでも、文・引数・往復の数は変わらない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			counter := pgcount.Start(t)
			var queries []testkit.ObservedQuery
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) },
				counter.Route, func(l *config.Loader) { l.DBConnection.MinConns, l.DBConnection.MaxConns = 1, 1 })
			observed := &commandService{db: observedDB, tracer: observability.NewMockInfraLayerTracer(t)}
			issue := func(ctx context.Context, salt string, count int) (pgcount.Counts, []testkit.ObservedQuery) {
				productID := uuidtestkit.NewTestFromSalt(t, salt)
				insertDiscontinuedProduct(ctx, t, observedDB, productID)
				insertRecipientsWithItem(ctx, t, observedDB, productID, count)
				params := newIssueParams(t, productID)
				queries = nil
				counter.Reset()

				got, err := observed.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				require.Equal(t, int64(count), got.IssuedCouponCount)
				return counter.Snapshot(), queries
			}

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			withinRolledBackTx(ctx, t, observedDB, func(ctx context.Context) {
				// 1 回目は文の準備の往復が加わるので、比べない。
				issue(ctx, "cs_count_warm", 1)
				oneCounts, oneQueries := issue(ctx, "cs_count_one", 1)
				threeCounts, threeQueries := issue(ctx, "cs_count_three", 3)
				manyCounts, manyQueries := issue(ctx, "cs_count_many", 8192)

				assert.Equal(t, 2, oneCounts.RoundTrips)
				assert.Len(t, oneCounts.Binds, 2)
				assert.Equal(t, oneCounts, threeCounts)
				assert.Equal(t, oneCounts, manyCounts)
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "coupon.list_discontinue_affected_carts", Status: "success"},
					{Name: "coupon.insert_all", Status: "success"},
				}, oneQueries)
				assert.Equal(t, oneQueries, threeQueries)
				assert.Equal(t, oneQueries, manyQueries)
			})
		})

		t.Run("対象のカートがゲストのものだけのときは、影響したカートの数を返し、検索の1文だけを送る", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observed := &commandService{db: observedDB, tracer: observability.NewMockInfraLayerTracer(t)}

			withinRolledBackTx(t.Context(), t, observedDB, func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_no_recipient_product")
				insertDiscontinuedProduct(ctx, t, observedDB, productID)
				insertCartWithItem(ctx, t, observedDB, uuidtestkit.NewTestFromSalt(t, "cs_no_recipient_cart"), productID, nil)
				params := newIssueParams(t, productID)
				queries = nil

				got, err := observed.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, command.IssueDiscontinuationCouponsResult{AffectedCartCount: 1}, got)
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "coupon.list_discontinue_affected_carts", Status: "success"},
				}, queries)
			})
		})

		t.Run("確定済みユーザーへ1人1枚を発行し件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_issue_product")
				userA := uuidtestkit.NewTestFromSalt(t, "cs_issue_user_a")
				userB := uuidtestkit.NewTestFromSalt(t, "cs_issue_user_b")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userA, false)
				insertRecipientUser(ctx, t, testDB, userB, false)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_issue_cart_a"), productID, &userA)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_issue_cart_b"), productID, &userB)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(2), got.AffectedCartCount)
				assert.Equal(t, int64(2), got.AffectedUserCount)
				assert.Equal(t, int64(2), got.IssuedCouponCount)
				assert.Len(t, findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID()), 2)
			})
		})

		t.Run("発行したクーポンは定率かつカテゴリ限定で受給者ごとに別のidを持つ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_shape_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_shape_user")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userID, false)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_shape_cart"), productID, &userID)

				params := newIssueParams(t, productID)
				_, err := svc.IssueDiscontinuationCoupons(ctx, params)
				require.NoError(t, err)

				issued := findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID())
				require.Len(t, issued, 1)
				assert.Equal(t, coupon.DiscountKindRate.Code(), int(issued[0].DiscountKind))
				assert.Equal(t, coupon.ScopeKindCategory.Code(), int(issued[0].ScopeKind))
				assert.Equal(t, params.Scope.TargetID(), issued[0].ScopeTargetID)
				assert.Equal(t, userID, issued[0].UserID)
				assert.True(t, params.Discount.Value().Equal(issued[0].DiscountValue))
				assert.True(t, params.ExpiresAt.Equal(issued[0].ExpiresAt))
				assert.True(t, params.IssuedAt.Equal(issued[0].IssuedAt))
			})
		})

		t.Run("ゲストのカートは影響件数に数えるが受給者にならず発行もしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_guest_product")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_guest_cart"), productID, nil)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
				assert.Zero(t, got.IssuedCouponCount)
				assert.Empty(t, findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID()))
			})
		})

		t.Run("退会済みユーザーは受給者にならない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_deleted_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_deleted_user")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userID, true)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_deleted_cart"), productID, &userID)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Zero(t, got.IssuedCouponCount)
			})
		})

		t.Run("受給者ごとに別のidを採番する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_ids_product")
				userA := uuidtestkit.NewTestFromSalt(t, "cs_ids_user_a")
				userB := uuidtestkit.NewTestFromSalt(t, "cs_ids_user_b")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userA, false)
				insertRecipientUser(ctx, t, testDB, userB, false)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_ids_cart_a"), productID, &userA)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_ids_cart_b"), productID, &userB)

				params := newIssueParams(t, productID)
				_, err := svc.IssueDiscontinuationCoupons(ctx, params)
				require.NoError(t, err)

				issued := findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID())
				assert.ElementsMatch(t, []uuid.UUID{userA, userB}, ownersOf(issued))
				distinct := map[uuid.UUID]bool{}
				for _, c := range issued {
					distinct[c.ID] = true
				}
				assert.Len(t, distinct, 2)
			})
		})

		t.Run("どのカートにも入っていない商品は発行を行わない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_untouched_product")
				insertDiscontinuedProduct(ctx, t, testDB, productID)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Zero(t, got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
				assert.Zero(t, got.IssuedCouponCount)
			})
		})

		t.Run("ゲスト・退会済み・期限切れ・別の商品が混ざっても、カート数と受給者を条件どおりに分ける", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_mixed_product")
				active := uuidtestkit.NewTestFromSalt(t, "cs_mixed_active")
				withdrawn := uuidtestkit.NewTestFromSalt(t, "cs_mixed_withdrawn")
				expired := uuidtestkit.NewTestFromSalt(t, "cs_mixed_expired")
				otherProductID := uuidtestkit.NewTestFromSalt(t, "cs_mixed_other_product")
				otherOwner := uuidtestkit.NewTestFromSalt(t, "cs_mixed_other_owner")
				expiredCart := uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_expired")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, active, false)
				insertRecipientUser(ctx, t, testDB, withdrawn, true)
				insertRecipientUser(ctx, t, testDB, expired, false)
				insertDiscontinuedProduct(ctx, t, testDB, otherProductID)
				insertRecipientUser(ctx, t, testDB, otherOwner, false)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_other"), otherProductID, &otherOwner)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_guest"), productID, nil)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_withdrawn"), productID, &withdrawn)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_active"), productID, &active)
				insertCartWithItem(ctx, t, testDB, expiredCart, productID, &expired)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, testDB, expiredCart, params.IssuedAt.Add(-time.Microsecond))

				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(3), got.AffectedCartCount)
				assert.Equal(t, int64(1), got.AffectedUserCount)
				assert.Equal(t, int64(1), got.IssuedCouponCount)
				assert.Equal(t, []uuid.UUID{active}, ownersOf(findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID())))
			})
		})

		t.Run("期限切れのカートしか無ければ、影響件数も発行も0になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_expired_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_expired_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "cs_expired_cart")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userID, false)
				insertCartWithItem(ctx, t, testDB, cartID, productID, &userID)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, testDB, cartID, params.IssuedAt.Add(-time.Microsecond))

				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, command.IssueDiscontinuationCouponsResult{}, got)
				assert.Empty(t, findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID()))
			})
		})

		t.Run("期限ちょうどのカートの所有者には発行する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_edge_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_edge_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "cs_edge_cart")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userID, false)
				insertCartWithItem(ctx, t, testDB, cartID, productID, &userID)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, testDB, cartID, params.IssuedAt)

				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Equal(t, int64(1), got.IssuedCouponCount)
			})
		})

		t.Run("問い合わせの間に明細が増えても受給者数はカート数を上回らない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			productID := uuidtestkit.NewTestFromSalt(t, "cs_race_product")
			first := uuidtestkit.NewTestFromSalt(t, "cs_race_user_first")
			late := uuidtestkit.NewTestFromSalt(t, "cs_race_user_late")
			firstCart := uuidtestkit.NewTestFromSalt(t, "cs_race_cart_first")
			lateCart := uuidtestkit.NewTestFromSalt(t, "cs_race_cart_late")
			lateItem := uuidtestkit.NewTestFromSalt(t, "cs_race_item_late")
			commitDiscontinuedProduct(ctx, t, testDB, productID)
			commitRecipientCart(ctx, t, testDB, first, firstCart)
			commitRecipientCart(ctx, t, testDB, late, lateCart)
			insertCartItem(ctx, t, testDB, firstCart, productID)
			params := newIssueParams(t, productID)
			var (
				queries []testkit.ObservedQuery
				addErr  error
			)
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) {
				queries = append(queries, q)
				if len(queries) == 1 {
					// ここで試験を止めると接続が返らず、後片付けが終わらない。
					q := query.Use(driver.Gorm(ctx, testDB))
					addErr = q.CartItem.WithContext(driver.WithQueryName(ctx, "coupon.test_insert_late_item")).
						Omit(q.CartItem.AddedAt, q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
						Create(&model.CartItem{ID: lateItem, CartID: lateCart, ProductID: productID, Quantity: 1})
				}
			})
			racing := &commandService{db: observedDB, tracer: observability.NewMockInfraLayerTracer(t)}

			got, err := racing.IssueDiscontinuationCoupons(ctx, params)
			require.NoError(t, addErr)
			require.NoError(t, err)
			assert.Equal(t, command.IssueDiscontinuationCouponsResult{
				AffectedCartCount: 1, AffectedUserCount: 1, IssuedCouponCount: 1,
			}, got)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "coupon.list_discontinue_affected_carts", Status: "success"},
				{Name: "coupon.insert_all", Status: "success"},
			}, queries)

			reread, err := svc.IssueDiscontinuationCoupons(ctx, params)
			require.NoError(t, err)
			assert.Equal(t, command.IssueDiscontinuationCouponsResult{
				AffectedCartCount: 2, AffectedUserCount: 2, IssuedCouponCount: 2,
			}, reread)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := svc.IssueDiscontinuationCoupons(
				ctx, newIssueParams(t, uuidtestkit.NewTestFromSalt(t, "cs_canceled_product")),
			)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("クーポンの挿入が失敗したときもErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			setupCtx, cancelSetup := context.WithTimeout(t.Context(), time.Minute)
			defer cancelSetup()

			productID := uuidtestkit.NewTestFromSalt(t, "cs_insert_canceled_product")
			userID := uuidtestkit.NewTestFromSalt(t, "cs_insert_canceled_user")
			cartID := uuidtestkit.NewTestFromSalt(t, "cs_insert_canceled_cart")
			commitDiscontinuedProduct(setupCtx, t, testDB, productID)
			commitRecipientCart(setupCtx, t, testDB, userID, cartID)
			insertCartItem(setupCtx, t, testDB, cartID, productID)

			ctx, cancel := context.WithCancel(setupCtx)
			defer cancel()
			var queries []testkit.ObservedQuery
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) {
				queries = append(queries, q)
				cancel()
			})
			canceling := &commandService{db: observedDB, tracer: observability.NewMockInfraLayerTracer(t)}
			params := newIssueParams(t, productID)

			got, err := canceling.IssueDiscontinuationCoupons(ctx, params)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, command.IssueDiscontinuationCouponsResult{}, got)
			require.NotEmpty(t, queries)
			assert.Equal(t, testkit.ObservedQuery{
				Name: "coupon.list_discontinue_affected_carts", Status: "success",
			}, queries[0])
			assert.Empty(t, findCouponsOfUsers(setupCtx, t, testDB, userID))
		})

		t.Run("有効期限が発行日時以前の場合、集約の検証で弾き1行も挿入しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "cs_invalid_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_invalid_user")
				insertDiscontinuedProduct(ctx, t, testDB, productID)
				insertRecipientUser(ctx, t, testDB, userID, false)
				insertCartWithItem(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "cs_invalid_cart"), productID, &userID)

				params := newIssueParams(t, productID)
				params.ExpiresAt = params.IssuedAt

				_, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.ErrorIs(t, err, coupon.ErrInvalidExpiresAt)
				assert.Empty(t, findScopedCoupons(ctx, t, testDB, *params.Scope.TargetID()))
			})
		})
	})
}
