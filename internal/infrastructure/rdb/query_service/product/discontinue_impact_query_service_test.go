package product

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象（users.prefecture_id / purchases.status_id が要求する行）。
const (
	seedPrefecture = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"
	// 購入ステータスマスタ（seed 済み）。進行中を 1 つと、終端のすべてを使う。
	seedShippedStatusID   = "5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d"
	seedCompletedStatusID = "1904bf76-7d37-4288-bc15-359d2512ac91"
	seedCanceledStatusID  = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
	seedDeliveredStatusID = "6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e"
)

// interleavingTracer は、SELECT を送る直前に、それより前に送った SELECT を before へ渡します。
type interleavingTracer struct {
	executed []string
	before   func(executed []string)
}

// insertDiscontinueUser は、廃番の影響見積もりが数える確定済みユーザーを挿入します。
// deleted が true のときは退会済みとして挿入し、母集団から外れることを確かめられるようにします。
func insertDiscontinueUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, deleted bool) {
	t.Helper()
	row := &model.User{
		ID: id, FirstName: "Impact", LastName: "User", Email: "impact-" + id.String() + "@example.com", Phone: "0000000000",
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

// insertDiscontinueCart は、対象商品の明細を 1 件持つカートを挿入します。owner が nil ならゲストのカートです。
func insertDiscontinueCart(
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

func (i *interleavingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "SELECT") {
		i.before(i.executed)
		i.executed = append(i.executed, data.SQL)
	}

	return ctx
}

func (*interleavingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func newInterleavingDB(t *testing.T, tracer *interleavingTracer) driver.DatabaseDriver {
	t.Helper()

	cfg := config.MockConfigForTest(t)
	db, err := driver.NewTracedDB(
		config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer,
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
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

// deleteCommittedRows は、コミット済みの検証用の行を、参照する側から順に消します。カートの明細は、カートと一緒に消えます。
// 本体の期限が切れていても消せるよう、期限は独立に取ります。
func deleteCommittedRows(ctx context.Context, t *testing.T, db driver.DatabaseDriver, productID, userID, cartID uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	q := daoquery.Use(driver.Gorm(ctx, db))
	_, cartErr := q.Cart.WithContext(driver.WithQueryName(ctx, "test.delete_cart")).
		Where(q.Cart.ID.Eq(cartID)).
		Delete()
	_, userErr := q.User.WithContext(driver.WithQueryName(ctx, "test.delete_user")).
		Where(q.User.ID.Eq(userID)).
		Delete()
	_, productErr := q.Product.WithContext(driver.WithQueryName(ctx, "test.delete_product")).
		Where(q.Product.ID.Eq(productID)).
		Delete()
	require.NoError(t, xerrors.Join(cartErr, userErr, productErr))
}

// insertImpactProduct は、廃番対象となる商品を挿入します。
func insertImpactProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_product")).
		Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
		Create(&model.Product{
			ID: id, Name: "廃番対象-" + id.String(), Price: decimaltestkit.MustParse(t, "100"), Quantity: 10,
			StatusID: parseID(t, seedStatusInStock), CategoryID: parseID(t, seedCategory),
		}))
}

// insertImpactPurchase は、対象商品の明細を持つ購入を 1 件挿入します。
// statusID で進行中と終端を撃ち分け、終端が母集団から外れることを確かめられるようにします。
func insertImpactPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID, productID, userID uuid.UUID, statusID string,
) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "test.create_purchase")).
		Omit(q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
		Create(&model.Purchase{
			ID: purchaseID, Code: "code-" + purchaseID.String(), UserID: userID, StatusID: parseID(t, statusID),
			SubtotalAmount: 100, TotalAmount: 100, DiscountAmount: 0, OrderedAt: time.Now(),
		}))
	insertImpactDetail(ctx, t, db, uuidtestkit.NewTestFromSalt(t, "detail_of_"+purchaseID.String()), purchaseID, productID)
}

func insertImpactDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id, purchaseID, productID uuid.UUID) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "test.create_purchase_detail")).
		Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
		Create(&model.PurchaseDetail{
			ID: id, PurchaseID: purchaseID, ProductID: productID, Quantity: 1, UnitPrice: decimaltestkit.MustParse(t, "100"),
		}))
}

func TestNewDiscontinueImpactQueryService(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したクエリサービス実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			svc, ok := NewDiscontinueImpactQueryService(testDB, observability.NewNoopTracerFactory(t)).(*discontinueImpactService)
			require.True(t, ok)
			assert.Equal(t, testDB, svc.db)
			assert.NotNil(t, svc.tracer)
		})
	})
}

func Test_discontinueImpactService_EstimateDiscontinueImpact(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &discontinueImpactService{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}
	now := time.Now().Truncate(time.Microsecond)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのカートにも入っていない商品は3件数とも0を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_untouched_product")
				insertImpactProduct(ctx, t, testDB, productID)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Zero(t, got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
				assert.Zero(t, got.InProgressPurchaseCount)
			})
		})

		t.Run("ゲストのカートはカート数に数えるが受給者数には数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_guest_product")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueCart(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "impact_guest_cart"), productID, nil)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
			})
		})

		t.Run("退会済みユーザーのカートはカート数に数えるが受給者数には数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_deleted_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_deleted_user")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, true)
				insertDiscontinueCart(
					ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "impact_deleted_cart"), productID, &userID,
				)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Zero(t, got.AffectedUserCount)
			})
		})

		t.Run("確定済みユーザーのカートは両方に数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_active_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_active_user")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				insertDiscontinueCart(
					ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "impact_active_cart"), productID, &userID,
				)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Equal(t, int64(1), got.AffectedUserCount)
			})
		})

		t.Run("進行中の購入がある場合、進行中件数に数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_inprogress_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_inprogress_user")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				insertImpactPurchase(
					ctx, t, testDB,
					uuidtestkit.NewTestFromSalt(t, "impact_inprogress_purchase"), productID, userID, seedShippedStatusID,
				)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.InProgressPurchaseCount)
			})
		})

		t.Run("購入の件数を数え、同じ商品の明細が2行ある購入も1件とする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_twodetails_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_twodetails_user")
				purchaseID := uuidtestkit.NewTestFromSalt(t, "impact_twodetails_purchase")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				insertImpactPurchase(ctx, t, testDB, purchaseID, productID, userID, seedShippedStatusID)
				insertImpactDetail(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "impact_twodetails_second"), purchaseID, productID)
				anotherID := uuidtestkit.NewTestFromSalt(t, "impact_twodetails_another")
				insertImpactPurchase(ctx, t, testDB, anotherID, productID, userID, seedShippedStatusID)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(2), got.InProgressPurchaseCount)
			})
		})

		t.Run("終端ステータスの購入は進行中件数に数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_terminal_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_terminal_user")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				for _, statusID := range []string{seedCompletedStatusID, seedCanceledStatusID, seedDeliveredStatusID} {
					purchaseID := uuidtestkit.NewTestFromSalt(t, "impact_terminal_"+statusID)
					insertImpactPurchase(ctx, t, testDB, purchaseID, productID, userID, statusID)
				}

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Zero(t, got.InProgressPurchaseCount)
			})
		})

		t.Run("他の商品のカートは母集団に入らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target := uuidtestkit.NewTestFromSalt(t, "impact_target_product")
				other := uuidtestkit.NewTestFromSalt(t, "impact_other_product")
				insertImpactProduct(ctx, t, testDB, target)
				insertImpactProduct(ctx, t, testDB, other)
				insertDiscontinueCart(ctx, t, testDB, uuidtestkit.NewTestFromSalt(t, "impact_other_cart"), other, nil)

				got, err := svc.EstimateDiscontinueImpact(ctx, target, now)

				require.NoError(t, err)
				assert.Zero(t, got.AffectedCartCount)
			})
		})

		t.Run("期限切れのカートは数えず、行を消した後も同じ結果になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_expired_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_expired_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "impact_expired_cart")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				insertDiscontinueCart(ctx, t, testDB, cartID, productID, &userID)
				setCartExpiry(ctx, t, testDB, cartID, now.Add(-time.Microsecond))

				before, err := svc.EstimateDiscontinueImpact(ctx, productID, now)
				require.NoError(t, err)
				q := daoquery.Use(driver.Gorm(ctx, testDB))
				_, err = q.Cart.WithContext(driver.WithQueryName(ctx, "test.delete_cart")).
					Where(q.Cart.ID.Eq(cartID)).
					Delete()
				require.NoError(t, err)
				after, err := svc.EstimateDiscontinueImpact(ctx, productID, now)
				require.NoError(t, err)

				assert.Zero(t, before.AffectedCartCount)
				assert.Zero(t, before.AffectedUserCount)
				assert.Equal(t, before, after)
			})
		})

		t.Run("期限ちょうどのカートは両方に数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := uuidtestkit.NewTestFromSalt(t, "impact_edge_product")
				userID := uuidtestkit.NewTestFromSalt(t, "impact_edge_user")
				cartID := uuidtestkit.NewTestFromSalt(t, "impact_edge_cart")
				insertImpactProduct(ctx, t, testDB, productID)
				insertDiscontinueUser(ctx, t, testDB, userID, false)
				insertDiscontinueCart(ctx, t, testDB, cartID, productID, &userID)
				setCartExpiry(ctx, t, testDB, cartID, now)

				got, err := svc.EstimateDiscontinueImpact(ctx, productID, now)

				require.NoError(t, err)
				assert.Equal(t, int64(1), got.AffectedCartCount)
				assert.Equal(t, int64(1), got.AffectedUserCount)
			})
		})

		t.Run("問い合わせの間に明細が増えても受給者数はカート数を上回らない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			productID := uuidtestkit.NewTestFromSalt(t, "impact_race_product")
			userID := uuidtestkit.NewTestFromSalt(t, "impact_race_user")
			cartID := uuidtestkit.NewTestFromSalt(t, "impact_race_cart")
			t.Cleanup(func() {
				deleteCommittedRows(ctx, t, testDB, productID, userID, cartID)
			})
			insertImpactProduct(ctx, t, testDB, productID)
			insertDiscontinueUser(ctx, t, testDB, userID, false)
			insertCart(ctx, t, testDB, cartID, &userID)

			itemID := uuidtestkit.NewTestFromSalt(t, "impact_race_item")
			added := false
			var addErr error
			// 問い合わせの途中で試験を止めると、使用中の接続が返らず DB を閉じられないので、エラーは後で確かめる。
			addItem := sync.OnceFunc(func() {
				added = true
				addErr = insertCartItem(ctx, testDB, itemID, cartID, productID)
			})
			addItemAfterCartQuery := func(executed []string) {
				if slices.ContainsFunc(executed, func(sql string) bool { return strings.Contains(sql, "cart_items") }) {
					addItem()
				}
			}
			racing := &discontinueImpactService{
				db:     newInterleavingDB(t, &interleavingTracer{before: addItemAfterCartQuery}),
				tracer: observability.NewMockInfraLayerTracer(t),
			}

			got, err := racing.EstimateDiscontinueImpact(ctx, productID, now)
			require.NoError(t, err)
			require.True(t, added)
			require.NoError(t, addErr)
			assert.Equal(t, got.AffectedCartCount, got.AffectedUserCount)

			reread, err := svc.EstimateDiscontinueImpact(ctx, productID, now)
			require.NoError(t, err)
			assert.Equal(t, int64(1), reread.AffectedCartCount)
			assert.Equal(t, int64(1), reread.AffectedUserCount)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := svc.EstimateDiscontinueImpact(ctx, uuidtestkit.NewTestFromSalt(t, "impact_canceled"), now)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("2本目の問い合わせが失敗したときもErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			interrupted := &interleavingTracer{before: func(executed []string) {
				if len(executed) == 1 {
					cancel()
				}
			}}
			canceling := &discontinueImpactService{db: newInterleavingDB(t, interrupted), tracer: observability.NewMockInfraLayerTracer(t)}

			_, err := canceling.EstimateDiscontinueImpact(ctx, uuidtestkit.NewTestFromSalt(t, "impact_second_canceled"), now)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.Len(t, interrupted.executed, 2)
			assert.Contains(t, interrupted.executed[1], "purchase_details")
		})
	})
}
