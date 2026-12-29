package user

import (
	"context"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/cart/cartfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/coupon/couponfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedPurgeCategoryID は、クーポンの適用範囲が指す既存 seed の商品カテゴリです。
const seedPurgeCategoryID = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"

// seedGeneralRoleID は、既存 seed の一般ロール ID です（user_roles の FK を満たすために使います）。
const seedGeneralRoleID = "a1b2c3d4-0000-4000-8000-000000000002"

const (
	// purgeDeleted は、参照する行を PurgeByIDs が先に消す扱いです。
	purgeDeleted purgeHandling = iota + 1
	// purgeExcluded は、参照する行を持つユーザーを usecase が対象から外す扱いです。
	purgeExcluded
	// purgeCascaded は、参照する行を ON DELETE CASCADE が消す扱いです。
	purgeCascaded
)

const (
	listForeignKeysSQL = `SELECT conrelid::regclass::text AS child, conname::text AS name, confrelid::regclass::text AS parent,
		confdeltype = 'c' AS cascades FROM pg_constraint WHERE contype = 'f' ORDER BY 1, 2`

	createCartRefsSQL = "CREATE TABLE purge_test_cart_refs (cart_id UUID CONSTRAINT purge_test_cart_fk REFERENCES carts (id))"
	insertCartRefSQL  = "INSERT INTO purge_test_cart_refs (cart_id) VALUES ($1)"

	createClaimRefsSQL = "CREATE TABLE purge_test_claim_refs (ref_id UUID CONSTRAINT purge_test_claim_fk REFERENCES campaign_claims (id))"
	insertClaimRefSQL  = "INSERT INTO purge_test_claim_refs (ref_id) VALUES ($1)"

	createCouponRefsSQL = "CREATE TABLE purge_test_coupon_refs (ref_id UUID CONSTRAINT purge_test_coupon_fk REFERENCES coupons (id))"
	insertCouponRefSQL  = "INSERT INTO purge_test_coupon_refs (ref_id) VALUES ($1)"

	createIdentityRefsSQL = "CREATE TABLE purge_test_identity_refs (ref_id UUID CONSTRAINT purge_test_identity_fk REFERENCES user_identities (id))"
	insertIdentityRefSQL  = "INSERT INTO purge_test_identity_refs (ref_id) VALUES ($1)"

	createRoleRefsSQL = `CREATE TABLE purge_test_role_refs (user_id UUID, role_id UUID,
		CONSTRAINT purge_test_role_fk FOREIGN KEY (user_id, role_id) REFERENCES user_roles (user_id, role_id))`
	insertRoleRefSQL = "INSERT INTO purge_test_role_refs (user_id, role_id) VALUES ($1, $2)"
)

// purgeCutoff は、シード済みの論理削除ユーザーを候補に含めないよう、その削除日時より前に置いています。
var purgeCutoff = time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC)

// purgeHandlings は、物理削除が消す行を参照する外部キーと、その扱いです。扱いが purgeDeleted なら
// PurgeByIDs が、purgeExcluded なら PurgeUsecase が、実際にそうしていることを確かめてから足します。
var purgeHandlings = map[purgeForeignKeyID]purgeHandling{
	{"campaign_claims", "campaign_claims_coupon_id_foreign"}:           purgeDeleted,
	{"campaign_claims", "campaign_claims_user_id_foreign"}:             purgeDeleted,
	{"cart_items", "cart_items_cart_id_foreign"}:                       purgeCascaded,
	{"carts", "carts_user_id_foreign"}:                                 purgeDeleted,
	{"coupons", "coupons_user_id_foreign"}:                             purgeDeleted,
	{"inquiries", "inquiries_user_id_foreign"}:                         purgeExcluded,
	{"inquiry_messages", "inquiry_messages_author_subject_id_foreign"}: purgeExcluded,
	{"purchases", "purchases_coupon_id_foreign"}:                       purgeExcluded,
	{"purchases", "purchases_user_id_foreign"}:                         purgeExcluded,
	{"user_identities", "user_identities_user_id_foreign"}:             purgeDeleted,
	{"user_roles", "user_roles_user_id_foreign"}:                       purgeDeleted,
}

// purgeHandling は、参照する側の行を物理削除がどう扱うかです。
type purgeHandling int

// purgeForeignKeyID は、外部キーを持つ表と制約の名前です。制約の名前は、表ごとにしか一意ではありません。
type purgeForeignKeyID struct {
	Child string
	Name  string
}

type purgeForeignKey struct {
	purgeForeignKeyID

	Parent   string
	Cascades bool
}

func parseUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// insertPurgeUser は、deletedAt が nil のとき未削除のユーザーを挿入します。
func insertPurgeUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id string, deletedAt *time.Time) uuid.UUID {
	t.Helper()

	return userfixture.InsertUser(ctx, t, db, userfixture.User{
		ID: parseUUID(t, id), FirstName: "Purge", Email: "purge-" + id + "@example.com", DeletedAt: deletedAt,
	})
}

func insertPurgeUserDependents(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID, identityID string,
) uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user.test_insert_identity")).
		Omit(q.UserIdentity.CreatedAt, q.UserIdentity.UpdatedAt).
		Create(&model.UserIdentity{
			ID: parseUUID(t, identityID), UserID: userID, Issuer: "https://purge.example.com", Subject: "sub-" + identityID,
		}))
	require.NoError(t, q.UserRole.WithContext(driver.WithQueryName(ctx, "user.test_insert_user_role")).
		Omit(q.UserRole.CreatedAt, q.UserRole.UpdatedAt).
		Create(&model.UserRole{UserID: userID, RoleID: parseUUID(t, seedGeneralRoleID)}))

	suffix := identityID[len(identityID)-12:]
	couponID := couponfixture.InsertCoupon(ctx, t, db, couponfixture.Coupon{
		ID: parseUUID(t, "eeeeeeee-3333-4000-8000-"+suffix), UserID: userID, DiscountKind: 2,
		DiscountValue: decimaltestkit.MustParse(t, "0.10"), ScopeKind: 2, ScopeTargetID: new(parseUUID(t, seedPurgeCategoryID)),
	})
	campaign, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "user.test_take_campaign")).Order(q.Campaign.ID).Take()
	require.NoError(t, err, "seed 済みのキャンペーンがありません")
	claimedAt, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	require.NoError(t, q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "user.test_insert_campaign_claim")).
		Omit(q.CampaignClaim.CreatedAt, q.CampaignClaim.UpdatedAt).
		Create(&model.CampaignClaim{
			ID: parseUUID(t, "eeeeeeee-7777-4000-8000-"+suffix), CampaignID: campaign.ID, UserID: userID, CouponID: couponID,
			ClaimedAt: claimedAt,
		}))

	return insertPurgeCart(ctx, t, db, &userID, suffix)
}

// insertPurgeCart は、明細を 1 件持つカートを用意します。ownerID=nil でゲストのカートになります。
func insertPurgeCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, ownerID *uuid.UUID, suffix string) uuid.UUID {
	t.Helper()

	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	cartID := cartfixture.InsertCart(ctx, t, db, cartfixture.Cart{
		ID: parseUUID(t, "eeeeeeee-4444-4000-8000-"+suffix), UserID: ownerID, ExpiresAt: now.Add(30 * 24 * time.Hour),
	})
	q := query.Use(driver.Gorm(ctx, db))
	product, err := q.Product.WithContext(driver.WithQueryName(ctx, "user.test_take_product")).Order(q.Product.ID).Take()
	require.NoError(t, err, "seed 済みの商品がありません")
	cartfixture.InsertCartItem(ctx, t, db, cartfixture.CartItem{
		ID: parseUUID(t, "eeeeeeee-5555-4000-8000-"+suffix), CartID: cartID, ProductID: product.ID,
	})

	return cartID
}

func countUsers(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_count_users")).Where(q.User.ID.Eq(id)).Count()
	require.NoError(t, err)
	return count
}

func countIdentities(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user.test_count_identities")).
		Where(q.UserIdentity.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func countRoles(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.UserRole.WithContext(driver.WithQueryName(ctx, "user.test_count_user_roles")).
		Where(q.UserRole.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func countCoupons(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "user.test_count_coupons")).
		Where(q.Coupon.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func countClaims(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "user.test_count_campaign_claims")).
		Where(q.CampaignClaim.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func countCarts(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Cart.WithContext(driver.WithQueryName(ctx, "user.test_count_carts")).Where(q.Cart.ID.Eq(id)).Count()
	require.NoError(t, err)
	return count
}

func countCartsOfUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Cart.WithContext(driver.WithQueryName(ctx, "user.test_count_carts_of_user")).
		Where(q.Cart.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func countCartItems(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "user.test_count_cart_items")).
		Where(q.CartItem.CartID.Eq(cartID)).
		Count()
	require.NoError(t, err)
	return count
}

func Test_repository_FindDeletedBefore(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	// ID の昇順が keyset の前進順になるよう、末尾だけが異なる固定 ID を用意する。
	oldest := "eeeeeeee-0000-4000-8000-000000000001"
	middle := "eeeeeeee-0000-4000-8000-000000000002"
	newest := "eeeeeeee-0000-4000-8000-000000000003"
	withinRetention := "eeeeeeee-0000-4000-8000-000000000004"
	notDeleted := "eeeeeeee-0000-4000-8000-000000000005"
	atCutoff := "eeeeeeee-0000-4000-8000-000000000006"

	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	afterCutoff := time.Date(2010, time.January, 1, 0, 0, 0, 0, time.UTC)

	insertFixtures := func(ctx context.Context, t *testing.T) (uuid.UUID, uuid.UUID, uuid.UUID) {
		t.Helper()
		oldestID := insertPurgeUser(ctx, t, testDB, oldest, &deletedAt)
		middleID := insertPurgeUser(ctx, t, testDB, middle, &deletedAt)
		newestID := insertPurgeUser(ctx, t, testDB, newest, &deletedAt)
		insertPurgeUser(ctx, t, testDB, withinRetention, &afterCutoff)
		insertPurgeUser(ctx, t, testDB, notDeleted, nil)
		return oldestID, middleID, newestID
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cutoffより古い論理削除済みユーザーだけをID昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, newestID := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{oldestID, middleID, newestID}, got)
			})
		})

		t.Run("retention内の論理削除済みユーザーと未削除ユーザーは返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFixtures(ctx, t)
				withinID, err := uuid.Parse(withinRetention)
				require.NoError(t, err)
				notDeletedID, err := uuid.Parse(notDeleted)
				require.NoError(t, err)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.NotContains(t, got, withinID)
				assert.NotContains(t, got, notDeletedID)
			})
		})

		t.Run("afterIDを指定するとその境界より後ろだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, newestID := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, &oldestID, 100)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{middleID, newestID}, got)
			})
		})

		t.Run("limitで取得件数を打ち切る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, _ := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 2)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{oldestID, middleID}, got)
			})
		})

		t.Run("limit=0なら候補があっても空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 0)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("削除日時の順がIDの順と逆でも、IDの昇順で全候補をたどれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				later := deletedAt.Add(time.Hour)
				latest := deletedAt.Add(2 * time.Hour)
				firstID := insertPurgeUser(ctx, t, testDB, oldest, &latest)
				secondID := insertPurgeUser(ctx, t, testDB, middle, &later)
				thirdID := insertPurgeUser(ctx, t, testDB, newest, &deletedAt)

				firstPage, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 2)
				require.NoError(t, err)
				require.Equal(t, []uuid.UUID{firstID, secondID}, firstPage)

				secondPage, err := repo.FindDeletedBefore(ctx, purgeCutoff, &secondID, 2)
				require.NoError(t, err)
				assert.Equal(t, []uuid.UUID{thirdID}, secondPage)
			})
		})

		t.Run("候補が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertPurgeUser(ctx, t, testDB, notDeleted, nil)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("cutoffちょうどに削除されたユーザーは候補に含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				atCutoffID := insertPurgeUser(ctx, t, testDB, atCutoff, &purgeCutoff)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.NotContains(t, got, atCutoffID)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limitが負数の場合、ErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			got, err := repo.FindDeletedBefore(context.Background(), purgeCutoff, nil, -1)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

// listForeignKeys は、スキーマにあるすべての外部キーを返します。
func listForeignKeys(ctx context.Context, t *testing.T, db driver.DatabaseDriver) []purgeForeignKey {
	t.Helper()
	var rows []struct {
		Child, Name, Parent string
		Cascades            bool
	}
	require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_list_foreign_keys"), db).
		Raw(listForeignKeysSQL).Scan(&rows).Error)
	keys := make([]purgeForeignKey, len(rows))
	for i, r := range rows {
		keys[i] = purgeForeignKey{
			Child: r.Child, Name: r.Name, Parent: r.Parent, Cascades: r.Cascades,
		}
	}
	return keys
}

// purgeForeignKeyProblems は、users から物理削除が消す表をたどり、handlings と合わない外部キーを返します。
func purgeForeignKeyProblems(keys []purgeForeignKey, handlings map[purgeForeignKeyID]purgeHandling) []string {
	var problems []string
	used := map[purgeForeignKeyID]bool{}
	seen := map[string]bool{"users": true}
	for queue := []string{"users"}; len(queue) > 0; queue = queue[1:] {
		for _, key := range keys {
			if key.Parent != queue[0] {
				continue
			}
			used[key.purgeForeignKeyID] = true
			label := key.Name + "（" + key.Child + " → " + key.Parent + "）"
			handling, ok := handlings[key.purgeForeignKeyID]
			switch {
			case !ok:
				problems = append(problems, label+": 物理削除での扱いが決まっていない")
			case (handling == purgeCascaded) != key.Cascades:
				problems = append(problems, label+": ON DELETE CASCADE の有無が扱いと合わない")
			case handling != purgeExcluded && !seen[key.Child]:
				seen[key.Child] = true
				queue = append(queue, key.Child)
			}
		}
	}
	for id := range handlings {
		if !used[id] {
			problems = append(problems, id.Name+"（"+id.Child+"）: 物理削除が消す表を参照する外部キーに無い")
		}
	}
	slices.Sort(problems)
	return problems
}

func Test_purgeForeignKeyProblems(t *testing.T) {
	t.Parallel()

	ordersUser := purgeForeignKeyID{"orders", "orders_user"}
	ticketsUser := purgeForeignKeyID{"tickets", "tickets_user"}
	ticketLogs := purgeForeignKeyID{"ticket_logs", "ticket_logs_ticket"}
	keys := []purgeForeignKey{
		{purgeForeignKeyID: ordersUser, Parent: "users"},
		{purgeForeignKeyID: ticketsUser, Parent: "users"},
		{purgeForeignKeyID: ticketLogs, Parent: "tickets", Cascades: true},
		{purgeForeignKeyID: purgeForeignKeyID{"order_items", "order_items_order"}, Parent: "orders"},
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消す表への外部キーがすべて分類されていれば、対象から外す表の先は問わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, purgeForeignKeyProblems(keys, map[purgeForeignKeyID]purgeHandling{
				ordersUser: purgeExcluded, ticketsUser: purgeDeleted, ticketLogs: purgeCascaded,
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類の無い外部キーを、users からも、一緒に消す表からもたどって返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"orders_user（orders → users）: 物理削除での扱いが決まっていない",
				"ticket_logs_ticket（ticket_logs → tickets）: 物理削除での扱いが決まっていない",
			}, purgeForeignKeyProblems(keys, map[purgeForeignKeyID]purgeHandling{ticketsUser: purgeDeleted}))
		})

		t.Run("CASCADE の有無が扱いと合わない外部キーを、どちら向きでも返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"ticket_logs_ticket（ticket_logs → tickets）: ON DELETE CASCADE の有無が扱いと合わない",
			}, purgeForeignKeyProblems(keys, map[purgeForeignKeyID]purgeHandling{
				ordersUser: purgeExcluded, ticketsUser: purgeDeleted, ticketLogs: purgeExcluded,
			}))
			assert.Contains(t, purgeForeignKeyProblems(keys, map[purgeForeignKeyID]purgeHandling{
				ordersUser: purgeExcluded, ticketsUser: purgeCascaded, ticketLogs: purgeCascaded,
			}), "tickets_user（tickets → users）: ON DELETE CASCADE の有無が扱いと合わない")
		})

		t.Run("ほかの表にある同じ名前の外部キーを、分類済みと取り違えない", func(t *testing.T) {
			t.Parallel()

			sameName := purgeForeignKey{purgeForeignKeyID: purgeForeignKeyID{"notes", "tickets_user"}, Parent: "users"}
			assert.Equal(t, []string{"tickets_user（notes → users）: 物理削除での扱いが決まっていない"},
				purgeForeignKeyProblems([]purgeForeignKey{keys[1], sameName}, map[purgeForeignKeyID]purgeHandling{
					ticketsUser: purgeDeleted,
				}))
			assert.Equal(t, []string{
				"tickets_user（notes → users）: 物理削除での扱いが決まっていない",
				"tickets_user（tickets）: 物理削除が消す表を参照する外部キーに無い",
			}, purgeForeignKeyProblems([]purgeForeignKey{sameName}, map[purgeForeignKeyID]purgeHandling{
				ticketsUser: purgeDeleted,
			}))
		})

		t.Run("もう無い外部キーの分類を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dropped（gone）: 物理削除が消す表を参照する外部キーに無い"},
				purgeForeignKeyProblems(nil, map[purgeForeignKeyID]purgeHandling{{"gone", "dropped"}: purgeDeleted}))
		})
	})
}

func Test_repository_PurgeByIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	target := "eeeeeeee-1111-4000-8000-000000000001"
	survivor := "eeeeeeee-1111-4000-8000-000000000002"
	alive := "eeeeeeee-1111-4000-8000-000000000003"
	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ユーザーを従属データごと削除し削除件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000001")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), got)
				assert.Equal(t, int64(0), countIdentities(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countRoles(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countCoupons(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countClaims(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countCarts(ctx, t, testDB, cartID))
				assert.Equal(t, int64(0), countCartItems(ctx, t, testDB, cartID))
				assert.Equal(t, int64(0), countUsers(ctx, t, testDB, targetID))
			})
		})

		t.Run("カートを持つ複数のユーザーをまとめて削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				firstID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				firstCartID := insertPurgeUserDependents(ctx, t, testDB, firstID, "eeeeeeee-2222-4000-8000-000000000008")
				secondID := insertPurgeUser(ctx, t, testDB, survivor, &deletedAt)
				secondCartID := insertPurgeUserDependents(ctx, t, testDB, secondID, "eeeeeeee-2222-4000-8000-000000000009")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{firstID, secondID})
				require.NoError(t, err)

				assert.Equal(t, int64(2), got)
				assert.Equal(t, int64(0), countCarts(ctx, t, testDB, firstCartID))
				assert.Equal(t, int64(0), countCarts(ctx, t, testDB, secondCartID))
				assert.Equal(t, int64(0), countCartItems(ctx, t, testDB, firstCartID))
				assert.Equal(t, int64(0), countCartItems(ctx, t, testDB, secondCartID))
			})
		})

		t.Run("在籍中のユーザーと重複したIDが混ざっても、退会済みのユーザーだけを1回ずつ数えて削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				targetCartID := insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000011")
				aliveID := insertPurgeUser(ctx, t, testDB, alive, nil)
				aliveCartID := insertPurgeUserDependents(ctx, t, testDB, aliveID, "eeeeeeee-2222-4000-8000-000000000012")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID, aliveID, targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), got)
				assert.Equal(t, int64(0), countUsers(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countCarts(ctx, t, testDB, targetCartID))
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countIdentities(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countRoles(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countCoupons(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countClaims(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, aliveCartID))
			})
		})

		t.Run("引数の上限の65535個を超えるIDを渡しても、対象のユーザーと従属データだけを削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000013")
				survivorID := insertPurgeUser(ctx, t, testDB, survivor, &deletedAt)
				insertPurgeUserDependents(ctx, t, testDB, survivorID, "eeeeeeee-2222-4000-8000-000000000014")

				ids := make([]uuid.UUID, 0, 65536)
				for len(ids) < 65535 {
					id, err := uuid.New()
					require.NoError(t, err)
					ids = append(ids, id)
				}
				ids = append(ids, targetID)

				got, err := repo.PurgeByIDs(ctx, ids)
				require.NoError(t, err)

				assert.Equal(t, int64(1), got)
				assert.Equal(t, int64(0), countUsers(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countIdentities(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countRoles(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countCoupons(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countClaims(ctx, t, testDB, targetID))
				assert.Equal(t, int64(0), countCartsOfUser(ctx, t, testDB, targetID))
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countIdentities(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countRoles(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countCoupons(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countClaims(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countCartsOfUser(ctx, t, testDB, survivorID))
			})
		})

		t.Run("対象外のユーザーと従属データ、ゲストのカートは残る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000002")
				survivorID := insertPurgeUser(ctx, t, testDB, survivor, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, testDB, survivorID, "eeeeeeee-2222-4000-8000-000000000003")
				guestCartID := insertPurgeCart(ctx, t, testDB, nil, "000000000006")

				_, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), countIdentities(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countRoles(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countCoupons(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countClaims(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countCartItems(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, guestCartID))
				assert.Equal(t, int64(1), countCartItems(ctx, t, testDB, guestCartID))
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, survivorID))
			})
		})

		t.Run("論理削除されていないユーザーは従属データを含め削除しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				aliveID := insertPurgeUser(ctx, t, testDB, alive, nil)
				cartID := insertPurgeUserDependents(ctx, t, testDB, aliveID, "eeeeeeee-2222-4000-8000-000000000005")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{aliveID})
				require.NoError(t, err)

				assert.Equal(t, int64(0), got)
				assert.Equal(t, int64(1), countIdentities(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countRoles(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countCoupons(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countClaims(ctx, t, testDB, aliveID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countCartItems(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, aliveID))
			})
		})

		t.Run("消す行を参照する外部キーは、すべて物理削除での扱いが決まっている", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				keys := listForeignKeys(ctx, t, testDB)
				assert.Empty(t, purgeForeignKeyProblems(keys, purgeHandlings),
					"PurgeByIDs か PurgeUsecase を直し、purgeHandlings に扱いを足す")
			})
		})

		t.Run("対象が空なら何も削除せず0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				survivorID := insertPurgeUser(ctx, t, testDB, survivor, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, testDB, survivorID, "eeeeeeee-2222-4000-8000-000000000004")

				got, err := repo.PurgeByIDs(ctx, nil)
				require.NoError(t, err)

				assert.Equal(t, int64(0), got)
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, survivorID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countCartItems(ctx, t, testDB, cartID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("従属データが残る参照を持つユーザーは削除できずエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				purchasefixture.InsertPurchase(ctx, t, testDB, purchasefixture.Purchase{
					UserID: targetID, SubtotalAmount: 1000, TaxAmount: 100, TotalAmount: 1100,
				})

				_, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("カートを削除できなければ、エラーを正規化して返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000010")
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_create_cart_refs"), testDB).
					Exec(createCartRefsSQL).Error)
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_insert_cart_ref"), testDB).
					Exec(insertCartRefSQL, cartID).Error)

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})

				assert.Zero(t, got)
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				require.ErrorContains(t, err, "purge_test_cart_fk")
			})
		})

		t.Run("ユーザーを削除できなければ、先に消した従属データも呼び出し元のトランザクションで戻せる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000007")
				q := query.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.Inquiry.WithContext(driver.WithQueryName(ctx, "user.test_insert_inquiry")).
					Omit(q.Inquiry.CreatedAt, q.Inquiry.UpdatedAt).
					Create(&model.Inquiry{ID: parseUUID(t, "eeeeeeee-6666-4000-8000-000000000001"), UserID: targetID}))
				rollback, err := testkit.Savepoint(ctx, testDB)
				require.NoError(t, err)

				_, err = repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				assertPgError(t, err, "23503", "inquiries_user_id_foreign")

				require.NoError(t, rollback())
				assert.Equal(t, int64(1), countIdentities(ctx, t, testDB, targetID))
				assert.Equal(t, int64(1), countRoles(ctx, t, testDB, targetID))
				assert.Equal(t, int64(1), countClaims(ctx, t, testDB, targetID))
				assert.Equal(t, int64(1), countCoupons(ctx, t, testDB, targetID))
				assert.Equal(t, int64(1), countCarts(ctx, t, testDB, cartID))
				assert.Equal(t, int64(1), countCartItems(ctx, t, testDB, cartID))
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			targetID, err := uuid.Parse(target)
			require.NoError(t, err)

			got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
			assert.Zero(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_purgeDependents(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	const targetUser = "eeeeeeee-1111-4000-8000-000000000021"
	countAllLinks := func(ctx context.Context, t *testing.T, userID uuid.UUID) int64 {
		t.Helper()

		return countClaims(ctx, t, testDB, userID) + countCoupons(ctx, t, testDB, userID) +
			countCartsOfUser(ctx, t, testDB, userID) + countIdentities(ctx, t, testDB, userID) + countRoles(ctx, t, testDB, userID)
	}
	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

	assertBlockedBy := func(
		t *testing.T, constraint, identityID string, block func(ctx context.Context, userID uuid.UUID) int64,
	) {
		t.Helper()

		txm.WithinTx(func(ctx context.Context) {
			targetID := insertPurgeUser(ctx, t, testDB, targetUser, &deletedAt)
			insertPurgeUserDependents(ctx, t, testDB, targetID, identityID)
			require.Equal(t, int64(1), block(ctx, targetID))

			err := repo.purgeDependents(ctx, []uuid.UUID{targetID})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assertPgError(t, err, "23503", constraint)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("従属する5つの表の行だけを消し、ユーザーの行は残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				targetID := insertPurgeUser(ctx, t, testDB, targetUser, &deletedAt)
				insertPurgeUserDependents(ctx, t, testDB, targetID, "eeeeeeee-2222-4000-8000-000000000021")
				require.Equal(t, int64(5), countAllLinks(ctx, t, targetID))

				require.NoError(t, repo.purgeDependents(ctx, []uuid.UUID{targetID}))

				assert.Equal(t, int64(0), countAllLinks(ctx, t, targetID))
				assert.Equal(t, int64(1), countUsers(ctx, t, testDB, targetID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			targetID, err := uuid.Parse(targetUser)
			require.NoError(t, err)

			require.ErrorIs(t, repo.purgeDependents(ctx, []uuid.UUID{targetID}), apperror.ErrCanceled)
		})

		t.Run("受け取り記録を削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t, "purge_test_claim_fk", "eeeeeeee-2222-4000-8000-000000000031", func(
				ctx context.Context, userID uuid.UUID,
			) int64 {
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_create_claim_refs"), testDB).
					Exec(createClaimRefsSQL).Error)
				q := query.Use(driver.Gorm(ctx, testDB))
				claim, err := q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "user.test_take_claim")).
					Where(q.CampaignClaim.UserID.Eq(userID)).
					Take()
				require.NoError(t, err)
				res := driver.Gorm(driver.WithQueryName(ctx, "user.test_insert_claim_ref"), testDB).
					Exec(insertClaimRefSQL, claim.ID)
				require.NoError(t, res.Error)
				return res.RowsAffected
			})
		})

		t.Run("クーポンを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t, "purge_test_coupon_fk", "eeeeeeee-2222-4000-8000-000000000032", func(
				ctx context.Context, userID uuid.UUID,
			) int64 {
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_create_coupon_refs"), testDB).
					Exec(createCouponRefsSQL).Error)
				q := query.Use(driver.Gorm(ctx, testDB))
				coupon, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "user.test_take_coupon")).
					Where(q.Coupon.UserID.Eq(userID)).
					Take()
				require.NoError(t, err)
				res := driver.Gorm(driver.WithQueryName(ctx, "user.test_insert_coupon_ref"), testDB).
					Exec(insertCouponRefSQL, coupon.ID)
				require.NoError(t, res.Error)
				return res.RowsAffected
			})
		})

		t.Run("認証の結び付けを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t, "purge_test_identity_fk", "eeeeeeee-2222-4000-8000-000000000033", func(
				ctx context.Context, userID uuid.UUID,
			) int64 {
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_create_identity_refs"), testDB).
					Exec(createIdentityRefsSQL).Error)
				q := query.Use(driver.Gorm(ctx, testDB))
				identity, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user.test_take_identity")).
					Where(q.UserIdentity.UserID.Eq(userID)).
					Take()
				require.NoError(t, err)
				res := driver.Gorm(driver.WithQueryName(ctx, "user.test_insert_identity_ref"), testDB).
					Exec(insertIdentityRefSQL, identity.ID)
				require.NoError(t, res.Error)
				return res.RowsAffected
			})
		})

		t.Run("ロールを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t, "purge_test_role_fk", "eeeeeeee-2222-4000-8000-000000000034", func(
				ctx context.Context, userID uuid.UUID,
			) int64 {
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "user.test_create_role_refs"), testDB).
					Exec(createRoleRefsSQL).Error)
				q := query.Use(driver.Gorm(ctx, testDB))
				role, err := q.UserRole.WithContext(driver.WithQueryName(ctx, "user.test_take_role")).
					Where(q.UserRole.UserID.Eq(userID)).
					Take()
				require.NoError(t, err)
				res := driver.Gorm(driver.WithQueryName(ctx, "user.test_insert_role_ref"), testDB).
					Exec(insertRoleRefSQL, role.UserID, role.RoleID)
				require.NoError(t, res.Error)
				return res.RowsAffected
			})
		})
	})
}

// createCartRow は、ユーザーのカートの行を足し、ID を返します。
func createCartRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "test.create_cart")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Create(&model.Cart{ID: id, UserID: &userID, ExpiresAt: time.Now().Add(time.Hour)}))
	return id
}

func Test_repository_purgeCarts(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("論理削除済みの対象のカートだけを消し、消した件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
				target := userfixture.InsertUser(ctx, t, testDB, userfixture.User{DeletedAt: &deletedAt})
				active := userfixture.InsertUser(ctx, t, testDB, userfixture.User{})
				other := userfixture.InsertUser(ctx, t, testDB, userfixture.User{DeletedAt: &deletedAt})
				createCartRow(ctx, t, testDB, target)
				activeCart := createCartRow(ctx, t, testDB, active)
				otherCart := createCartRow(ctx, t, testDB, other)

				got, err := repo.purgeCarts(ctx, []uuid.UUID{target, active})

				require.NoError(t, err)
				assert.Equal(t, int64(1), got)
				q := query.Use(driver.Gorm(ctx, testDB))
				left, err := q.Cart.WithContext(driver.WithQueryName(ctx, "test.find_carts")).
					Where(q.Cart.UserID.In(target, active, other)).
					Find()
				require.NoError(t, err)
				ids := make([]uuid.UUID, len(left))
				for i, row := range left {
					ids[i] = row.ID
				}
				assert.ElementsMatch(t, []uuid.UUID{activeCart, otherCart}, ids)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := repo.purgeCarts(ctx, []uuid.UUID{{}})
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
