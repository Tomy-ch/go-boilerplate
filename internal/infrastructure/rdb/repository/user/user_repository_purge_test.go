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
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/jackc/pgx/v5"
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

// insertPurgeUser は、deletedAt を明示したユーザーを挿入するヘルパーです。deletedAt=nil で未削除になります。
func insertPurgeUser(ctx context.Context, t *testing.T, db driver.DBTX, id string, deletedAt *time.Time) uuid.UUID {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO users "+
			"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, deleted_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)",
		id,
		"Purge",
		"User",
		"purge-"+id+"@example.com",
		"0000000000",
		"a03aaec4-3bd6-4bfb-8e47-2fbfa026d344", // 既存 seed の都道府県ID
		"City",
		"Street",
		"000-0000",
		deletedAt,
	)
	require.NoError(t, err)

	parsed, err := uuid.Parse(id)
	require.NoError(t, err)
	return parsed
}

// insertPurgeUserDependents は、ユーザーに従属する行を用意し、カートの ID を返します。
func insertPurgeUserDependents(ctx context.Context, t *testing.T, db driver.DBTX, userID uuid.UUID, identityID string) uuid.UUID {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO user_identities (id, user_id, issuer, subject) VALUES ($1,$2,$3,$4)",
		identityID, userID, "https://purge.example.com", "sub-"+identityID,
	)
	require.NoError(t, err)

	_, err = db.Exec(ctx,
		"INSERT INTO user_roles (user_id, role_id) VALUES ($1,$2)",
		userID, seedGeneralRoleID,
	)
	require.NoError(t, err)

	suffix := identityID[len(identityID)-12:]
	couponID := "eeeeeeee-3333-4000-8000-" + suffix
	insertPurgeUserCoupon(ctx, t, db, userID, couponID)
	tag, err := db.Exec(ctx,
		"INSERT INTO campaign_claims (id, campaign_id, user_id, coupon_id, claimed_at) "+
			"SELECT $1, id, $2, $3, NOW() FROM campaigns ORDER BY id LIMIT 1",
		"eeeeeeee-7777-4000-8000-"+suffix, userID, couponID,
	)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected(), "seed 済みのキャンペーンがありません")
	return insertPurgeCart(ctx, t, db, &userID, suffix)
}

// insertPurgeCart は、明細を 1 件持つカートを用意します。ownerID=nil でゲストのカートになります。
func insertPurgeCart(ctx context.Context, t *testing.T, db driver.DBTX, ownerID *uuid.UUID, suffix string) uuid.UUID {
	t.Helper()
	cartID, err := uuid.Parse("eeeeeeee-4444-4000-8000-" + suffix)
	require.NoError(t, err)

	var sessionToken *string
	if ownerID == nil {
		sessionToken = ptr.To("purge-guest-" + suffix)
	}
	_, err = db.Exec(ctx,
		"INSERT INTO carts (id, user_id, session_token, expires_at) VALUES ($1,$2,$3,NOW() + INTERVAL '30 days')",
		cartID, ownerID, sessionToken,
	)
	require.NoError(t, err)

	tag, err := db.Exec(ctx,
		"INSERT INTO cart_items (id, cart_id, product_id, quantity) SELECT $1, $2, id, 1 FROM products ORDER BY id LIMIT 1",
		"eeeeeeee-5555-4000-8000-"+suffix, cartID,
	)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected(), "seed 済みの商品がありません")
	return cartID
}

// insertPurgeUserCoupon は、指定ユーザーへ廃番の代替クーポンを 1 枚持たせます。
func insertPurgeUserCoupon(ctx context.Context, t *testing.T, db driver.DBTX, userID uuid.UUID, couponID string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO coupons "+
			"(id, user_id, discount_kind, discount_value, scope_kind, scope_target_id, expires_at, issued_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,NOW() + INTERVAL '30 days',NOW())",
		couponID, userID, 2, "0.10", 2, seedPurgeCategoryID,
	)
	require.NoError(t, err)
}

func countPurgeRows(ctx context.Context, t *testing.T, db driver.DBTX, query string, userID uuid.UUID) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.QueryRow(ctx, query, userID).Scan(&count))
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
		drv := driver.New(ctx, testDB)
		oldestID := insertPurgeUser(ctx, t, drv, oldest, &deletedAt)
		middleID := insertPurgeUser(ctx, t, drv, middle, &deletedAt)
		newestID := insertPurgeUser(ctx, t, drv, newest, &deletedAt)
		insertPurgeUser(ctx, t, drv, withinRetention, &afterCutoff)
		insertPurgeUser(ctx, t, drv, notDeleted, nil)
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
				drv := driver.New(ctx, testDB)
				later := deletedAt.Add(time.Hour)
				latest := deletedAt.Add(2 * time.Hour)
				firstID := insertPurgeUser(ctx, t, drv, oldest, &latest)
				secondID := insertPurgeUser(ctx, t, drv, middle, &later)
				thirdID := insertPurgeUser(ctx, t, drv, newest, &deletedAt)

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
				drv := driver.New(ctx, testDB)
				insertPurgeUser(ctx, t, drv, notDeleted, nil)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("cutoffちょうどに削除されたユーザーは候補に含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				atCutoffID := insertPurgeUser(ctx, t, drv, atCutoff, &purgeCutoff)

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
func listForeignKeys(ctx context.Context, t *testing.T, db driver.DBTX) []purgeForeignKey {
	t.Helper()
	rows, err := db.Query(ctx,
		"SELECT conrelid::regclass::text, conname::text, confrelid::regclass::text, confdeltype = 'c' "+
			"FROM pg_constraint WHERE contype = 'f' ORDER BY 1, 2",
	)
	require.NoError(t, err)
	keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[purgeForeignKey])
	require.NoError(t, err)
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

	const (
		countIdentities = "SELECT COUNT(*) FROM user_identities WHERE user_id = $1"
		countRoles      = "SELECT COUNT(*) FROM user_roles WHERE user_id = $1"
		countUsers      = "SELECT COUNT(*) FROM users WHERE id = $1"
		countCoupons    = "SELECT COUNT(*) FROM coupons WHERE user_id = $1"
		countClaims     = "SELECT COUNT(*) FROM campaign_claims WHERE user_id = $1"
		countCarts      = "SELECT COUNT(*) FROM carts WHERE id = $1"
		countCartItems  = "SELECT COUNT(*) FROM cart_items WHERE cart_id = $1"
	)

	target := "eeeeeeee-1111-4000-8000-000000000001"
	survivor := "eeeeeeee-1111-4000-8000-000000000002"
	alive := "eeeeeeee-1111-4000-8000-000000000003"
	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ユーザーを従属データごと削除し削除件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000001")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), got)
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countIdentities, targetID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countRoles, targetID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCoupons, targetID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countClaims, targetID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCarts, cartID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCartItems, cartID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countUsers, targetID))
			})
		})

		t.Run("カートを持つ複数のユーザーをまとめて削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				firstID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				firstCartID := insertPurgeUserDependents(ctx, t, drv, firstID, "eeeeeeee-2222-4000-8000-000000000008")
				secondID := insertPurgeUser(ctx, t, drv, survivor, &deletedAt)
				secondCartID := insertPurgeUserDependents(ctx, t, drv, secondID, "eeeeeeee-2222-4000-8000-000000000009")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{firstID, secondID})
				require.NoError(t, err)

				assert.Equal(t, int64(2), got)
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCarts, firstCartID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCarts, secondCartID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCartItems, firstCartID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCartItems, secondCartID))
			})
		})

		t.Run("在籍中のユーザーと重複したIDが混ざっても、退会済みのユーザーだけを1回ずつ数えて削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				targetCartID := insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000011")
				aliveID := insertPurgeUser(ctx, t, drv, alive, nil)
				aliveCartID := insertPurgeUserDependents(ctx, t, drv, aliveID, "eeeeeeee-2222-4000-8000-000000000012")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID, aliveID, targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), got)
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countUsers, targetID))
				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countCarts, targetCartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countUsers, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countIdentities, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countRoles, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCoupons, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countClaims, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, aliveCartID))
			})
		})

		t.Run("対象外のユーザーと従属データ、ゲストのカートは残る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000002")
				survivorID := insertPurgeUser(ctx, t, drv, survivor, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, drv, survivorID, "eeeeeeee-2222-4000-8000-000000000003")
				guestCartID := insertPurgeCart(ctx, t, drv, nil, "000000000006")

				_, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.NoError(t, err)

				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countIdentities, survivorID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countRoles, survivorID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCoupons, survivorID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countClaims, survivorID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCartItems, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, guestCartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCartItems, guestCartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countUsers, survivorID))
			})
		})

		t.Run("論理削除されていないユーザーは従属データを含め削除しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				aliveID := insertPurgeUser(ctx, t, drv, alive, nil)
				cartID := insertPurgeUserDependents(ctx, t, drv, aliveID, "eeeeeeee-2222-4000-8000-000000000005")

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{aliveID})
				require.NoError(t, err)

				assert.Equal(t, int64(0), got)
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countIdentities, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countRoles, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCoupons, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countClaims, aliveID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCartItems, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countUsers, aliveID))
			})
		})

		t.Run("消す行を参照する外部キーは、すべて物理削除での扱いが決まっている", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				keys := listForeignKeys(ctx, t, driver.New(ctx, testDB))
				assert.Empty(t, purgeForeignKeyProblems(keys, purgeHandlings),
					"PurgeByIDs か PurgeUsecase を直し、purgeHandlings に扱いを足す")
			})
		})

		t.Run("対象が空なら何も削除せず0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				survivorID := insertPurgeUser(ctx, t, drv, survivor, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, drv, survivorID, "eeeeeeee-2222-4000-8000-000000000004")

				got, err := repo.PurgeByIDs(ctx, nil)
				require.NoError(t, err)

				assert.Equal(t, int64(0), got)
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countUsers, survivorID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCartItems, cartID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("従属データが残る参照を持つユーザーは削除できずエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				_, err := drv.Exec(ctx,
					"INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount) "+
						"VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
					"eeeeeeee-3333-4000-8000-000000000001",
					"purge-repo-code-1",
					targetID,
					"a66c996c-86b2-41d8-9bdd-9b685fb7c47d", // 既存 seed の未処理ステータスID
					1000, 100, 0, 1100,
				)
				require.NoError(t, err)

				_, err = repo.PurgeByIDs(ctx, []uuid.UUID{targetID})

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})

		t.Run("カートを削除できなければ、エラーを正規化して返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000010")
				_, err := drv.Exec(ctx, "CREATE TABLE purge_test_cart_refs (cart_id UUID CONSTRAINT purge_test_cart_fk REFERENCES carts (id))")
				require.NoError(t, err)
				_, err = drv.Exec(ctx, "INSERT INTO purge_test_cart_refs (cart_id) VALUES ($1)", cartID)
				require.NoError(t, err)

				got, err := repo.PurgeByIDs(ctx, []uuid.UUID{targetID})

				assert.Zero(t, got)
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				require.ErrorContains(t, err, "purge_test_cart_fk")
			})
		})

		t.Run("ユーザーを削除できなければ、先に消した従属データも呼び出し元のトランザクションで戻せる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, target, &deletedAt)
				cartID := insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000007")
				_, err := drv.Exec(ctx, "INSERT INTO inquiries (id, user_id) VALUES ($1,$2)",
					"eeeeeeee-6666-4000-8000-000000000001", targetID)
				require.NoError(t, err)
				_, err = drv.Exec(ctx, "SAVEPOINT before_purge")
				require.NoError(t, err)

				_, err = repo.PurgeByIDs(ctx, []uuid.UUID{targetID})
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				assertPgError(t, err, "23503", "inquiries_user_id_foreign")

				_, err = drv.Exec(ctx, "ROLLBACK TO SAVEPOINT before_purge")
				require.NoError(t, err)
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countIdentities, targetID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countRoles, targetID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countClaims, targetID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCoupons, targetID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCarts, cartID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, countCartItems, cartID))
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

	const (
		targetUser    = "eeeeeeee-1111-4000-8000-000000000021"
		countAllLinks = "SELECT (SELECT COUNT(*) FROM campaign_claims WHERE user_id = $1) + (SELECT COUNT(*) FROM coupons WHERE user_id = $1) " +
			"+ (SELECT COUNT(*) FROM carts WHERE user_id = $1) + (SELECT COUNT(*) FROM user_identities WHERE user_id = $1) " +
			"+ (SELECT COUNT(*) FROM user_roles WHERE user_id = $1)"
	)
	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

	assertBlockedBy := func(t *testing.T, createRefs, insertRef, constraint, identityID string) {
		t.Helper()

		txm.WithinTx(func(ctx context.Context) {
			drv := driver.New(ctx, testDB)
			targetID := insertPurgeUser(ctx, t, drv, targetUser, &deletedAt)
			insertPurgeUserDependents(ctx, t, drv, targetID, identityID)
			_, err := drv.Exec(ctx, createRefs)
			require.NoError(t, err)
			tag, err := drv.Exec(ctx, insertRef, targetID)
			require.NoError(t, err)
			require.Equal(t, int64(1), tag.RowsAffected())

			err = repo.purgeDependents(ctx, []uuid.UUID{targetID})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assertPgError(t, err, "23503", constraint)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("従属する5つの表の行だけを消し、ユーザーの行は残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				targetID := insertPurgeUser(ctx, t, drv, targetUser, &deletedAt)
				insertPurgeUserDependents(ctx, t, drv, targetID, "eeeeeeee-2222-4000-8000-000000000021")
				require.Equal(t, int64(5), countPurgeRows(ctx, t, drv, countAllLinks, targetID))

				require.NoError(t, repo.purgeDependents(ctx, []uuid.UUID{targetID}))

				assert.Equal(t, int64(0), countPurgeRows(ctx, t, drv, countAllLinks, targetID))
				assert.Equal(t, int64(1), countPurgeRows(ctx, t, drv, "SELECT COUNT(*) FROM users WHERE id = $1", targetID))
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

			assertBlockedBy(t,
				"CREATE TABLE purge_test_claim_refs (ref_id UUID CONSTRAINT purge_test_claim_fk REFERENCES campaign_claims (id))",
				"INSERT INTO purge_test_claim_refs SELECT id FROM campaign_claims WHERE user_id = $1",
				"purge_test_claim_fk", "eeeeeeee-2222-4000-8000-000000000031")
		})

		t.Run("クーポンを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t,
				"CREATE TABLE purge_test_coupon_refs (ref_id UUID CONSTRAINT purge_test_coupon_fk REFERENCES coupons (id))",
				"INSERT INTO purge_test_coupon_refs SELECT id FROM coupons WHERE user_id = $1",
				"purge_test_coupon_fk", "eeeeeeee-2222-4000-8000-000000000032")
		})

		t.Run("認証の結び付けを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(t,
				"CREATE TABLE purge_test_identity_refs (ref_id UUID CONSTRAINT purge_test_identity_fk REFERENCES user_identities (id))",
				"INSERT INTO purge_test_identity_refs SELECT id FROM user_identities WHERE user_id = $1",
				"purge_test_identity_fk", "eeeeeeee-2222-4000-8000-000000000033")
		})

		t.Run("ロールを削除できなければ、外部キー違反をErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			assertBlockedBy(
				t,
				"CREATE TABLE purge_test_role_refs (user_id UUID, role_id UUID, "+
					"CONSTRAINT purge_test_role_fk FOREIGN KEY (user_id, role_id) REFERENCES user_roles (user_id, role_id))",
				"INSERT INTO purge_test_role_refs SELECT user_id, role_id FROM user_roles WHERE user_id = $1",
				"purge_test_role_fk",
				"eeeeeeee-2222-4000-8000-000000000034",
			)
		})
	})
}

// createUserRow は、ユーザーの行を足し、ID を返します。deletedAt=nil で未削除になります。
func createUserRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, salt string, deletedAt *time.Time) uuid.UUID {
	t.Helper()
	id := uuidtestkit.NewTestFromSalt(t, salt)
	prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
	require.NoError(t, err)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "test.create_user")).
		Omit(q.User.CreatedAt, q.User.UpdatedAt).
		Create(&model.User{
			ID: id, FirstName: "Purge", LastName: "User", Email: salt + "@example.com", Phone: "0000000000",
			PrefectureID: prefectureID, City: "City", Street: "Street", PostalCode: "000-0000", DeletedAt: deletedAt,
		}))
	return id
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
				target := createUserRow(ctx, t, testDB, "purge-target", &deletedAt)
				active := createUserRow(ctx, t, testDB, "purge-active", nil)
				other := createUserRow(ctx, t, testDB, "purge-other", &deletedAt)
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
