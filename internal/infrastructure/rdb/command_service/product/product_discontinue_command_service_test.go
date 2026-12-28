package product

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/driver"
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

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象。
const (
	seedStatusInStock = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategory      = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	seedPrefecture    = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"
)

const insertCartItemSQL = "INSERT INTO cart_items (id, cart_id, product_id, quantity) VALUES ($1,$2,$3,1)"

var errRollback = xerrors.New("roll back the verification rows")

// committedRow は、コミットした検証用の行の削除文と、その対象の ID です。
type committedRow struct {
	deleteSQL string
	id        uuid.UUID
}

// insertRecipientUser は、クーポンの受給者となる確定済みユーザーを挿入します。
// deleted が true のときは退会済みとして挿入し、受給者から外れることを確かめられるようにします。
func insertRecipientUser(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, deleted bool) {
	t.Helper()
	deletedAt := "NULL"
	if deleted {
		deletedAt = "NOW()"
	}
	_, err := db.Exec(ctx,
		"INSERT INTO users "+
			"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, deleted_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,"+deletedAt+")",
		id, "Recipient", "User", "recipient-"+id.String()+"@example.com", "0000000000",
		seedPrefecture, "City", "Street", "000-0000",
	)
	require.NoError(t, err)
}

// insertCartWithItem は、対象商品の明細を 1 件持つカートを挿入します。owner が nil ならゲストのカートです。
func insertCartWithItem(
	ctx context.Context, t *testing.T, db driver.DBTX, cartID, productID uuid.UUID, owner *uuid.UUID,
) {
	t.Helper()
	// carts は所有者を user_id か session_token のどちらか一方だけ持つ（carts_owner_exclusive）。
	// ゲストのカートは後者で表すため、owner が nil のときは session_token を入れる。
	var sessionToken *string
	if owner == nil {
		token := "session-" + cartID.String()
		sessionToken = &token
	}

	_, err := db.Exec(ctx,
		"INSERT INTO carts (id, user_id, session_token, expires_at) VALUES ($1,$2,$3,NOW() + INTERVAL '1 day')",
		cartID, owner, sessionToken,
	)
	require.NoError(t, err)

	insertCartItem(ctx, t, db, cartID, productID)
}

// setCartExpiry は、カートの有効期限を書き換えます。
func setCartExpiry(ctx context.Context, t *testing.T, db driver.DBTX, cartID uuid.UUID, expiresAt time.Time) {
	t.Helper()
	_, err := db.Exec(ctx, "UPDATE carts SET expires_at = $2 WHERE id = $1", cartID, expiresAt)
	require.NoError(t, err)
}

// deleteCommittedRows は、コミット済みの検証用の行を、子から順に削除します。
// 本体の期限が切れていても削除できるよう、期限は独立に取ります。
func deleteCommittedRows(ctx context.Context, t *testing.T, db driver.DBTX, targets []committedRow) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	var failures error
	for _, target := range targets {
		_, err := db.Exec(ctx, target.deleteSQL, target.id)
		failures = xerrors.Join(failures, err)
	}
	require.NoError(t, failures)
}

// commitDiscontinuedProduct は、廃番対象となる商品をコミットし、テストの終わりに消します。
// 呼び出し側が先に testkit.HoldSuiteSerialization を呼んでおきます。
func commitDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		deleteCommittedRows(ctx, t, db, []committedRow{{"DELETE FROM products WHERE id = $1", id}})
	})
	insertDiscontinuedProduct(ctx, t, db, id)
}

// commitRecipientCart は、確定済みユーザーの空のカートをコミットし、テストの終わりに消します。
// 明細が参照する商品より先に消えるよう、commitDiscontinuedProduct の後に呼びます。
func commitRecipientCart(ctx context.Context, t *testing.T, db driver.DBTX, userID, cartID uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		deleteCommittedRows(ctx, t, db, []committedRow{
			{"DELETE FROM coupons WHERE user_id = $1", userID},
			{"DELETE FROM cart_items WHERE cart_id = $1", cartID},
			{"DELETE FROM carts WHERE id = $1", cartID},
			{"DELETE FROM users WHERE id = $1", userID},
		})
	})
	insertRecipientUser(ctx, t, db, userID, false)
	_, err := db.Exec(ctx,
		"INSERT INTO carts (id, user_id, expires_at) VALUES ($1,$2,NOW() + INTERVAL '1 day')", cartID, userID)
	require.NoError(t, err)
}

// insertCartItem は、既にあるカートへ対象商品の明細を 1 件挿入します。
func insertCartItem(ctx context.Context, t *testing.T, db driver.DBTX, cartID, productID uuid.UUID) {
	t.Helper()
	_, err := db.Exec(ctx, insertCartItemSQL, uuidtestkit.NewTestFromSalt(t, "item_of_"+cartID.String()), cartID, productID)
	require.NoError(t, err)
}

func insertRecipientsWithItem(
	ctx context.Context, t *testing.T, db driver.DBTX, productID uuid.UUID, count int,
) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, count)
	for i := range ids {
		id, err := uuid.New()
		require.NoError(t, err)
		ids[i] = id
	}
	_, err := db.Exec(ctx,
		"INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code) "+
			"SELECT id, 'Recipient', 'User', 'recipient-' || id || '@example.com', '0000000000', $2, 'City', 'Street', '000-0000' "+
			"FROM unnest($1::uuid[]) AS id",
		ids, seedPrefecture,
	)
	require.NoError(t, err)
	_, err = db.Exec(ctx,
		"INSERT INTO carts (id, user_id, expires_at) "+
			"SELECT gen_random_uuid(), id, NOW() + INTERVAL '1 day' FROM unnest($1::uuid[]) AS id",
		ids,
	)
	require.NoError(t, err)
	_, err = db.Exec(ctx,
		"INSERT INTO cart_items (id, cart_id, product_id, quantity) "+
			"SELECT gen_random_uuid(), id, $2, 1 FROM carts WHERE user_id = ANY($1)",
		ids, productID,
	)
	require.NoError(t, err)

	return ids
}

// insertDiscontinuedProduct は、廃番対象となる商品を挿入します。
func insertDiscontinuedProduct(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO products "+
			"(id, name, description, price, quantity, stock_warning_threshold, status_id, category_id) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
		id, "廃番対象-"+id.String(), nil, 100, 10, nil, seedStatusInStock, seedCategory,
	)
	require.NoError(t, err)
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

	countCoupons := func(ctx context.Context, t *testing.T, db driver.DBTX, categoryID uuid.UUID) int {
		t.Helper()
		var count int
		row := db.QueryRow(ctx, "SELECT COUNT(*) FROM coupons WHERE scope_target_id = $1", categoryID)
		require.NoError(t, row.Scan(&count))

		return count
	}

	couponJSON := func(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) string {
		t.Helper()
		var row string
		require.NoError(t, db.QueryRow(ctx, "SELECT to_jsonb(c)::text FROM coupons AS c WHERE id = $1", id).Scan(&row))

		return row
	}

	requireOnePerRecipient := func(ctx context.Context, t *testing.T, productID uuid.UUID, count int) {
		t.Helper()
		drv := driver.New(ctx, testDB)
		insertDiscontinuedProduct(ctx, t, drv, productID)
		recipients := insertRecipientsWithItem(ctx, t, drv, productID, count)
		params := newIssueParams(t, productID)
		existing, err := uuid.New()
		require.NoError(t, err)
		_, err = drv.Exec(ctx,
			"INSERT INTO coupons (id, user_id, discount_kind, discount_value, scope_kind, scope_target_id, expires_at, issued_at) "+
				"VALUES ($1,$2,1,100,2,$3,$4,$5)",
			existing, recipients[0], *params.Scope.TargetID(), params.ExpiresAt, params.IssuedAt,
		)
		require.NoError(t, err)
		before := couponJSON(ctx, t, drv, existing)

		got, err := svc.IssueDiscontinuationCoupons(ctx, params)

		require.NoError(t, err)
		assert.Equal(t, command.IssueDiscontinuationCouponsResult{
			AffectedCartCount: int64(count), AffectedUserCount: int64(count), IssuedCouponCount: int64(count),
		}, got)
		rows, err := drv.Query(ctx,
			"SELECT user_id FROM coupons WHERE user_id = ANY($1) AND id <> $2", recipients, existing)
		require.NoError(t, err)
		owners, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		require.NoError(t, err)
		assert.ElementsMatch(t, recipients, owners)
		assert.Equal(t, before, couponJSON(ctx, t, drv, existing))
		var visible int
		require.NoError(t, testDB.QueryRow(ctx,
			"SELECT COUNT(*) FROM coupons WHERE user_id = ANY($1)", recipients).Scan(&visible))
		assert.Zero(t, visible)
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
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_capped_product")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				recipients := insertRecipientsWithItem(ctx, t, drv, productID, 1)
				params := newIssueParams(t, productID)
				capped, err := params.Discount.WithMaxAmount(500)
				require.NoError(t, err)
				params.Discount = capped

				_, err = svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				var maxAmount *int64
				require.NoError(t, drv.QueryRow(ctx,
					"SELECT discount_max_amount FROM coupons WHERE user_id = $1", recipients[0]).Scan(&maxAmount))
				assert.Equal(t, capped.MaxAmount(), maxAmount)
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
				drv := driver.New(ctx, observedDB)
				productID := uuidtestkit.NewTestFromSalt(t, salt)
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientsWithItem(ctx, t, drv, productID, count)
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
				drv := driver.New(ctx, observedDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_no_recipient_product")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_no_recipient_cart"), productID, nil)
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
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_issue_product")
				userA := uuidtestkit.NewTestFromSalt(t, "cs_issue_user_a")
				userB := uuidtestkit.NewTestFromSalt(t, "cs_issue_user_b")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userA, false)
				insertRecipientUser(ctx, t, drv, userB, false)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_issue_cart_a"), productID, &userA)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_issue_cart_b"), productID, &userB)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(2), got.AffectedCartCount)
				assert.Equal(t, int64(2), got.AffectedUserCount)
				assert.Equal(t, int64(2), got.IssuedCouponCount)
				assert.Equal(t, 2, countCoupons(ctx, t, drv, *params.Scope.TargetID()))
			})
		})

		t.Run("発行したクーポンは定率かつカテゴリ限定で受給者ごとに別のidを持つ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_shape_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_shape_user")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userID, false)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_shape_cart"), productID, &userID)

				params := newIssueParams(t, productID)
				_, err := svc.IssueDiscontinuationCoupons(ctx, params)
				require.NoError(t, err)

				var (
					discountKind  int16
					discountValue decimal.Decimal
					scopeKind     int16
					target        uuid.UUID
					owner         uuid.UUID
					expiresAt     time.Time
					issuedAt      time.Time
				)
				row := drv.QueryRow(ctx,
					"SELECT discount_kind, discount_value, scope_kind, scope_target_id, user_id, expires_at, issued_at "+
						"FROM coupons WHERE scope_target_id = $1",
					*params.Scope.TargetID(),
				)
				require.NoError(t, row.Scan(
					&discountKind, &discountValue, &scopeKind, &target, &owner, &expiresAt, &issuedAt,
				))

				assert.Equal(t, coupon.DiscountKindRate.Code(), int(discountKind))
				assert.Equal(t, coupon.ScopeKindCategory.Code(), int(scopeKind))
				assert.Equal(t, *params.Scope.TargetID(), target)
				assert.Equal(t, userID, owner)
				assert.True(t, params.Discount.Value().Equal(discountValue))
				assert.True(t, params.ExpiresAt.Equal(expiresAt))
				assert.True(t, params.IssuedAt.Equal(issuedAt))
			})
		})

		t.Run("ゲストのカートは影響件数に数えるが受給者にならず発行もしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_guest_product")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_guest_cart"), productID, nil)

				params := newIssueParams(t, productID)
				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
				assert.Zero(t, got.IssuedCouponCount)
				assert.Equal(t, 0, countCoupons(ctx, t, drv, *params.Scope.TargetID()))
			})
		})

		t.Run("退会済みユーザーは受給者にならない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_deleted_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_deleted_user")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userID, true)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_deleted_cart"), productID, &userID)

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
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_ids_product")
				userA := uuidtestkit.NewTestFromSalt(t, "cs_ids_user_a")
				userB := uuidtestkit.NewTestFromSalt(t, "cs_ids_user_b")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userA, false)
				insertRecipientUser(ctx, t, drv, userB, false)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_ids_cart_a"), productID, &userA)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_ids_cart_b"), productID, &userB)

				params := newIssueParams(t, productID)
				_, err := svc.IssueDiscontinuationCoupons(ctx, params)
				require.NoError(t, err)

				var distinct int
				row := drv.QueryRow(ctx,
					"SELECT COUNT(DISTINCT id) FROM coupons WHERE scope_target_id = $1", *params.Scope.TargetID())
				require.NoError(t, row.Scan(&distinct))
				assert.Equal(t, 2, distinct)
			})
		})

		t.Run("どのカートにも入っていない商品は発行を行わない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_untouched_product")
				insertDiscontinuedProduct(ctx, t, drv, productID)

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
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_mixed_product")
				active := uuidtestkit.NewTestFromSalt(t, "cs_mixed_active")
				withdrawn := uuidtestkit.NewTestFromSalt(t, "cs_mixed_withdrawn")
				expired := uuidtestkit.NewTestFromSalt(t, "cs_mixed_expired")
				otherProductID := uuidtestkit.NewTestFromSalt(t, "cs_mixed_other_product")
				otherOwner := uuidtestkit.NewTestFromSalt(t, "cs_mixed_other_owner")
				expiredCart := uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_expired")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, active, false)
				insertRecipientUser(ctx, t, drv, withdrawn, true)
				insertRecipientUser(ctx, t, drv, expired, false)
				insertDiscontinuedProduct(ctx, t, drv, otherProductID)
				insertRecipientUser(ctx, t, drv, otherOwner, false)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_other"), otherProductID, &otherOwner)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_guest"), productID, nil)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_withdrawn"), productID, &withdrawn)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_mixed_cart_active"), productID, &active)
				insertCartWithItem(ctx, t, drv, expiredCart, productID, &expired)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, drv, expiredCart, params.IssuedAt.Add(-time.Microsecond))

				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, int64(3), got.AffectedCartCount)
				assert.Equal(t, int64(1), got.AffectedUserCount)
				assert.Equal(t, int64(1), got.IssuedCouponCount)
				rows, err := drv.Query(ctx,
					"SELECT user_id FROM coupons WHERE scope_target_id = $1", *params.Scope.TargetID())
				require.NoError(t, err)
				owners, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
				require.NoError(t, err)
				assert.Equal(t, []uuid.UUID{active}, owners)
			})
		})

		t.Run("期限切れのカートしか無ければ、影響件数も発行も0になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_expired_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_expired_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "cs_expired_cart")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userID, false)
				insertCartWithItem(ctx, t, drv, cartID, productID, &userID)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, drv, cartID, params.IssuedAt.Add(-time.Microsecond))

				got, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.NoError(t, err)
				assert.Equal(t, command.IssueDiscontinuationCouponsResult{}, got)
				assert.Equal(t, 0, countCoupons(ctx, t, drv, *params.Scope.TargetID()))
			})
		})

		t.Run("期限ちょうどのカートの所有者には発行する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_edge_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_edge_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "cs_edge_cart")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userID, false)
				insertCartWithItem(ctx, t, drv, cartID, productID, &userID)
				params := newIssueParams(t, productID)
				setCartExpiry(ctx, t, drv, cartID, params.IssuedAt)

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
					_, addErr = testDB.Exec(ctx, insertCartItemSQL, lateItem, lateCart, productID)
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
			var issued int
			require.NoError(t, testDB.QueryRow(setupCtx,
				"SELECT COUNT(*) FROM coupons WHERE user_id = $1", userID).Scan(&issued))
			assert.Zero(t, issued)
		})

		t.Run("有効期限が発行日時以前の場合、集約の検証で弾き1行も挿入しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				productID := uuidtestkit.NewTestFromSalt(t, "cs_invalid_product")
				userID := uuidtestkit.NewTestFromSalt(t, "cs_invalid_user")
				insertDiscontinuedProduct(ctx, t, drv, productID)
				insertRecipientUser(ctx, t, drv, userID, false)
				insertCartWithItem(ctx, t, drv, uuidtestkit.NewTestFromSalt(t, "cs_invalid_cart"), productID, &userID)

				params := newIssueParams(t, productID)
				params.ExpiresAt = params.IssuedAt

				_, err := svc.IssueDiscontinuationCoupons(ctx, params)

				require.ErrorIs(t, err, coupon.ErrInvalidExpiresAt)
				assert.Equal(t, 0, countCoupons(ctx, t, drv, *params.Scope.TargetID()))
			})
		})
	})
}
