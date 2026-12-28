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
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgcount"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/command"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象。
const (
	seedStatusInStock = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategory      = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	seedPrefecture    = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"
)

// insertBatchSize は、1 つの文で挿入する行の数です。
const insertBatchSize = 1000

var errRollback = xerrors.New("roll back the verification rows")

// insertRecipientUser は、クーポンの受給者となる確定済みユーザーを挿入します。
// deleted が true のときは退会済みとして挿入し、受給者から外れることを確かめられるようにします。
func insertRecipientUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, deleted bool) {
	t.Helper()
	row := &model.User{
		ID: id, FirstName: "Recipient", LastName: "User", Email: "recipient-" + id.String() + "@example.com", Phone: "0000000000",
		PrefectureID: parseID(t, seedPrefecture), City: "City", Street: "Street", PostalCode: "000-0000",
	}
	if deleted {
		row.DeletedAt = ptr.To(time.Now())
	}
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "test.create_user")).
		Omit(q.User.CreatedAt, q.User.UpdatedAt).
		Create(row))
}

// insertCartWithItem は、対象商品の明細を 1 件持つカートを挿入します。owner が nil ならゲストのカートです。
func insertCartWithItem(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID, productID uuid.UUID, owner *uuid.UUID,
) {
	t.Helper()
	insertCart(ctx, t, db, cartID, owner)
	require.NoError(t, insertCartItem(ctx, db, uuidtestkit.NewTestFromSalt(t, "item_of_"+cartID.String()), cartID, productID))
}

// insertCart は、明細の無い、期限の来ていないカートを挿入します。owner が nil ならゲストのカートです。
func insertCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID uuid.UUID, owner *uuid.UUID) {
	t.Helper()
	row := &model.Cart{ID: cartID, UserID: owner, ExpiresAt: time.Now().Add(24 * time.Hour)}
	// carts は所有者を user_id か session_token のどちらか一方だけ持つ（carts_owner_exclusive）。
	if owner == nil {
		row.SessionToken = ptr.To("session-" + cartID.String())
	}
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "test.create_cart")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Create(row))
}

// insertCartItem は、カートへ商品の明細を 1 件挿入します。問い合わせの途中でも呼べるよう、試験を止めずにエラーを返します。
func insertCartItem(ctx context.Context, db driver.DatabaseDriver, id, cartID, productID uuid.UUID) error {
	q := daoquery.Use(driver.Gorm(ctx, db))
	return q.CartItem.WithContext(driver.WithQueryName(ctx, "test.create_cart_item")).
		Omit(q.CartItem.AddedAt, q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
		Create(&model.CartItem{ID: id, CartID: cartID, ProductID: productID, Quantity: 1})
}

func parseID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// setCartExpiry は、カートの有効期限を書き換えます。
func setCartExpiry(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID uuid.UUID, expiresAt time.Time) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	result, err := q.Cart.WithContext(driver.WithQueryName(ctx, "test.set_cart_expiry")).
		Where(q.Cart.ID.Eq(cartID)).
		UpdateSimple(q.Cart.ExpiresAt.Value(expiresAt))
	require.NoError(t, err)
	require.Equal(t, int64(1), result.RowsAffected)
}

// commitDiscontinuedProduct は、廃番対象となる商品をコミットし、テストの終わりに消します。
// 呼び出し側が先に testkit.HoldSuiteSerialization を呼んでおきます。
func commitDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		cleanupCtx, cancel := cleanupContext(ctx)
		defer cancel()
		q := daoquery.Use(driver.Gorm(cleanupCtx, db))
		_, err := q.Product.WithContext(driver.WithQueryName(cleanupCtx, "test.delete_product")).
			Where(q.Product.ID.Eq(id)).
			Delete()
		require.NoError(t, err)
	})
	insertDiscontinuedProduct(ctx, t, db, id)
}

// cleanupContext は、本体の期限が切れていても後片付けができるよう、期限を取り直したコンテキストを返します。
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
}

// commitRecipientCart は、確定済みユーザーの空のカートをコミットし、テストの終わりに消します。
// 明細が参照する商品より先に消えるよう、commitDiscontinuedProduct の後に呼びます。
func commitRecipientCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID, cartID uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		cleanupCtx, cancel := cleanupContext(ctx)
		defer cancel()
		q := daoquery.Use(driver.Gorm(cleanupCtx, db))
		_, couponErr := q.Coupon.WithContext(driver.WithQueryName(cleanupCtx, "test.delete_coupons")).
			Where(q.Coupon.UserID.Eq(userID)).
			Delete()
		_, cartErr := q.Cart.WithContext(driver.WithQueryName(cleanupCtx, "test.delete_cart")).
			Where(q.Cart.ID.Eq(cartID)).
			Delete()
		_, userErr := q.User.WithContext(driver.WithQueryName(cleanupCtx, "test.delete_user")).
			Where(q.User.ID.Eq(userID)).
			Delete()
		require.NoError(t, xerrors.Join(couponErr, cartErr, userErr))
	})
	insertRecipientUser(ctx, t, db, userID, false)
	insertCart(ctx, t, db, cartID, &userID)
}

func insertRecipientsWithItem(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, productID uuid.UUID, count int,
) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, count)
	users, carts, items := make([]*model.User, count), make([]*model.Cart, count), make([]*model.CartItem, count)
	expiresAt, prefectureID := time.Now().Add(24*time.Hour), parseID(t, seedPrefecture)
	for i := range ids {
		userID, cartID, itemID := newID(t), newID(t), newID(t)
		ids[i] = userID
		users[i] = &model.User{
			ID: userID, FirstName: "Recipient", LastName: "User", Email: "recipient-" + userID.String() + "@example.com",
			Phone: "0000000000", PrefectureID: prefectureID, City: "City", Street: "Street", PostalCode: "000-0000",
		}
		carts[i] = &model.Cart{ID: cartID, UserID: &userID, ExpiresAt: expiresAt}
		items[i] = &model.CartItem{ID: itemID, CartID: cartID, ProductID: productID, Quantity: 1}
	}

	q := daoquery.Use(driver.Gorm(ctx, db))
	// 1 つの文に書ける引数は 65,535 個までなので、分けて送る。
	for rows := range slices.Chunk(users, insertBatchSize) {
		require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "test.create_users")).
			Omit(q.User.CreatedAt, q.User.UpdatedAt).
			Create(rows...))
	}
	for rows := range slices.Chunk(carts, insertBatchSize) {
		require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "test.create_carts")).
			Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
			Create(rows...))
	}
	for rows := range slices.Chunk(items, insertBatchSize) {
		require.NoError(t, q.CartItem.WithContext(driver.WithQueryName(ctx, "test.create_cart_items")).
			Omit(q.CartItem.AddedAt, q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
			Create(rows...))
	}

	return ids
}

func newID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

// findCouponsOf は、受給者 userIDs のクーポンを返します。
func findCouponsOf(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userIDs ...uuid.UUID) []*model.Coupon {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.find_coupons")).
		Where(daoexpr.EqAny(q.Coupon.UserID, userIDs)).
		Find()
	require.NoError(t, err)
	return rows
}

// findCouponsFor は、適用範囲が categoryID のクーポンを返します。
func findCouponsFor(ctx context.Context, t *testing.T, db driver.DatabaseDriver, categoryID uuid.UUID) []*model.Coupon {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.find_coupons_by_target")).
		Where(q.Coupon.ScopeTargetID.Eq(categoryID)).
		Find()
	require.NoError(t, err)
	return rows
}

// insertDiscontinuedProduct は、廃番対象となる商品を挿入します。
func insertDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_product")).
		Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
		Create(&model.Product{
			ID: id, Name: "廃番対象-" + id.String(), Price: decimaltestkit.MustParse(t, "100"), Quantity: 10,
			StatusID: parseID(t, seedStatusInStock), CategoryID: parseID(t, seedCategory),
		}))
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

	requireOnePerRecipient := func(ctx context.Context, t *testing.T, productID uuid.UUID, count int) {
		t.Helper()
		insertDiscontinuedProduct(ctx, t, testDB, productID)
		recipients := insertRecipientsWithItem(ctx, t, testDB, productID, count)
		params := newIssueParams(t, productID)
		existing := newID(t)
		q := daoquery.Use(driver.Gorm(ctx, testDB))
		require.NoError(t, q.Coupon.WithContext(driver.WithQueryName(ctx, "test.create_coupon")).
			Omit(q.Coupon.CreatedAt, q.Coupon.UpdatedAt).
			Create(&model.Coupon{
				ID: existing, UserID: recipients[0], DiscountKind: 1, DiscountValue: decimaltestkit.MustParse(t, "100"),
				ScopeKind: 2, ScopeTargetID: params.Scope.TargetID(), ExpiresAt: params.ExpiresAt, IssuedAt: params.IssuedAt,
			}))
		before := findCouponsOf(ctx, t, testDB, recipients...)
		require.Len(t, before, 1)

		got, err := svc.IssueDiscontinuationCoupons(ctx, params)

		require.NoError(t, err)
		assert.Equal(t, command.IssueDiscontinuationCouponsResult{
			AffectedCartCount: int64(count), AffectedUserCount: int64(count), IssuedCouponCount: int64(count),
		}, got)
		after := findCouponsOf(ctx, t, testDB, recipients...)
		require.Len(t, after, count+1)
		var owners []uuid.UUID
		for _, row := range after {
			if row.ID == existing {
				assert.Equal(t, before[0], row)
				continue
			}
			owners = append(owners, row.UserID)
		}
		assert.ElementsMatch(t, recipients, owners)
		// トランザクションを持たないコンテキストで読むので、ほかの接続から見える行だけが返る。
		assert.Empty(t, findCouponsOf(t.Context(), t, testDB, recipients...))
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
				issued := findCouponsOf(ctx, t, testDB, recipients...)
				require.Len(t, issued, 1)
				assert.Equal(t, capped.MaxAmount(), issued[0].DiscountMaxAmount)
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
				assert.Len(t, findCouponsFor(ctx, t, testDB, *params.Scope.TargetID()), 2)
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

				issued := findCouponsFor(ctx, t, testDB, *params.Scope.TargetID())
				require.Len(t, issued, 1)
				got := issued[0]
				assert.Equal(t, coupon.DiscountKindRate.Code(), int(got.DiscountKind))
				assert.Equal(t, coupon.ScopeKindCategory.Code(), int(got.ScopeKind))
				assert.Equal(t, params.Scope.TargetID(), got.ScopeTargetID)
				assert.Equal(t, userID, got.UserID)
				assert.True(t, params.Discount.Value().Equal(got.DiscountValue))
				assert.True(t, params.ExpiresAt.Equal(got.ExpiresAt))
				assert.True(t, params.IssuedAt.Equal(got.IssuedAt))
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
				assert.Empty(t, findCouponsFor(ctx, t, testDB, *params.Scope.TargetID()))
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

		t.Run("同じ受給者でも1枚ずつ別のidを採番する", func(t *testing.T) {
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

				issued := findCouponsFor(ctx, t, testDB, *params.Scope.TargetID())
				require.Len(t, issued, 2)
				assert.NotEqual(t, issued[0].ID, issued[1].ID)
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
				issued := findCouponsFor(ctx, t, testDB, *params.Scope.TargetID())
				require.Len(t, issued, 1)
				assert.Equal(t, active, issued[0].UserID)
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
				assert.Empty(t, findCouponsFor(ctx, t, testDB, *params.Scope.TargetID()))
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
			require.NoError(t, insertCartItem(ctx, testDB, newID(t), firstCart, productID))
			params := newIssueParams(t, productID)
			var (
				queries []testkit.ObservedQuery
				addErr  error
			)
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) {
				queries = append(queries, q)
				if len(queries) == 1 {
					// ここで試験を止めると接続が返らず、後片付けが終わらない。
					addErr = insertCartItem(ctx, testDB, lateItem, lateCart, productID)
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
			require.NoError(t, insertCartItem(setupCtx, testDB, newID(t), cartID, productID))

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
			assert.Empty(t, findCouponsOf(setupCtx, t, testDB, userID))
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
				assert.Empty(t, findCouponsFor(ctx, t, testDB, *params.Scope.TargetID()))
			})
		})
	})
}
