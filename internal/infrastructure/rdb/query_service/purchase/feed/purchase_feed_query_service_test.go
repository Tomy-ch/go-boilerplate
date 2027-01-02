package feed

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

const (
	// statusCompletedID / statusCompletedName は、購入ステータスマスタ（seed 済み）の「完了」です。
	// JOIN によるステータス名解決の検証に用います。
	statusCompletedID   = "1904bf76-7d37-4288-bc15-359d2512ac91"
	statusCompletedName = "完了"
	// statusUnprocessedID / statusUnprocessedName は、購入ステータスマスタ（seed 済み）の「未処理」です。
	// ステータスごとに名称が正しく解決されることの検証に用います。
	statusUnprocessedID   = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
	statusUnprocessedName = "未処理"
	// seedStatusInStock / seedCategory は、明細から結合する商品の FK を満たすための seed 済みマスタです。
	seedStatusInStock = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategory      = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	// seedPrefecture は、利用者の FK を満たすための seed 済みの都道府県です。
	seedPrefecture = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"
	// defaultProductID / defaultProductName は、要約を検証しないケースが使う既定の商品です。
	defaultProductID   = "ffffffff-3333-4000-8000-000000000001"
	defaultProductName = "ワイヤレスイヤホン"
	// statusUnprocessedCode は、purchase_statuses.code（SMALLINT）と同じ幅で「未処理」を表す値です。
	statusUnprocessedCode int16 = 1
	// statusCompletedCode は、同じ幅で「完了」を表す値です。ステータス絞り込みの検証に用います。
	statusCompletedCode int16 = 5
	// unknownStatusCode は、購入ステータスマスタに存在しないコードです。既知でない指定の扱いの検証に用います。
	unknownStatusCode int16 = 99

	conditionOwner = "ffffffff-1111-4000-8000-000000000001"
	conditionOther = "ffffffff-1111-4000-8000-000000000002"
	conditionLow   = "ffffffff-2222-4000-8000-000000000001"
	conditionHigh  = "ffffffff-2222-4000-8000-000000000002"
	conditionOld   = "ffffffff-2222-4000-8000-000000000003"
	conditionExtra = "ffffffff-3333-4000-8000-000000000009"
)

// detailSeq は、insertPurchaseDetail が採番する明細 ID を一意に保つための連番です。
// テストは WithinTx で直列化されるため、単純な加算で足ります。
var detailSeq int

var conditionBase = time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

type feedPurchase struct {
	id, userID, statusID string
	total                int64
	orderedAt            time.Time
}

// insertFeedUser は、購入の FK 制約（user_id → users.id）を満たすためのユーザーを挿入するヘルパーです。
func insertFeedUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id string) {
	t.Helper()
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "test.create_user")).
		Omit(q.User.CreatedAt, q.User.UpdatedAt).
		Create(&model.User{
			ID: mustParseUUID(t, id), FirstName: "Feed", LastName: "User", Email: "feed-" + id + "@example.com", Phone: "0000000000",
			PrefectureID: mustParseUUID(t, seedPrefecture), City: "City", Street: "Street", PostalCode: "000-0000",
		}))
}

func insertFeedProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id, name string) {
	t.Helper()
	price, err := decimal.Parse("80000")
	require.NoError(t, err)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_product")).
		Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).
		Create(&model.Product{
			ID: mustParseUUID(t, id), Name: name, Price: price, Quantity: 20,
			StatusID: mustParseUUID(t, seedStatusInStock), CategoryID: mustParseUUID(t, seedCategory), PublishedAt: new(time.Now()),
		}))
}

// insertPurchaseDetail は、購入へ明細を 1 件足すヘルパーです。明細 ID は seq の昇順で並ぶよう組み立てるため、
// 先頭商品（明細 ID 昇順の先頭）がどれになるかを呼び出し側が決められます。
func insertPurchaseDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID, productID string, seq int) {
	t.Helper()
	price, err := decimal.Parse("80000")
	require.NoError(t, err)
	q := daoquery.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "test.create_purchase_detail")).
		Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
		Create(&model.PurchaseDetail{
			ID: mustParseUUID(t, fmt.Sprintf("ffffffff-4444-4000-8000-%012d", seq)), PurchaseID: mustParseUUID(t, purchaseID),
			ProductID: mustParseUUID(t, productID), Quantity: 2, UnitPrice: price,
		}))
}

// insertPurchase は、既定の商品の明細 1 件を伴う購入を挿入します。
func insertPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p feedPurchase) {
	t.Helper()
	insertPurchaseWithoutDetail(ctx, t, db, p)
	insertFeedProduct(ctx, t, db, defaultProductID, defaultProductName)
	detailSeq++
	insertPurchaseDetail(ctx, t, db, p.id, defaultProductID, detailSeq)
}

// insertPurchaseWithoutDetail は、購入集約を通さず、購入の行だけを挿入します。
func insertPurchaseWithoutDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p feedPurchase) {
	t.Helper()
	purchasefixture.InsertPurchase(ctx, t, db, purchasefixture.Purchase{
		ID: mustParseUUID(t, p.id), UserID: mustParseUUID(t, p.userID), StatusID: mustParseUUID(t, p.statusID),
		SubtotalAmount: p.total, TotalAmount: p.total, OrderedAt: p.orderedAt,
	})
}

// mustWindow は、境界の指定から検証済みの対象期間を組み立てます。
func mustWindow(t *testing.T, bounds timewindow.Bounds) timewindow.Window {
	t.Helper()
	w, err := timewindow.New(bounds)
	require.NoError(t, err)
	return w
}

func Test_service_FindFeedByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	svc := &service{tracer: lt, db: testDB}

	// seed データより必ず後ろ（新しい）に来るよう十分未来を基準にする。
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	// 所有者と、所有権フィルタ検証用の別ユーザー。
	owner := "ffffffff-1111-4000-8000-000000000001"
	other := "ffffffff-1111-4000-8000-0000000000ff"

	// 所有者の購入: tie ペア（同一 ordered_at・id 差）+ より古い 2 件。
	// ORDER BY ordered_at DESC, id DESC のため、同一 ordered_at では id が大きい tieHigh が先に来る。
	tieHigh := "ffffffff-2222-4000-8000-000000000002"
	tieLow := "ffffffff-2222-4000-8000-000000000001"
	mid := "ffffffff-2222-4000-8000-000000000003" // base-1h
	old := "ffffffff-2222-4000-8000-000000000004" // base-2h

	mustParse := func(s string) uuid.UUID {
		id, err := uuid.Parse(s)
		require.NoError(t, err)
		return id
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭ページとafterカーソルで所有者の購入がkeyset安定順に次ページを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{tieLow, owner, statusCompletedID, 200, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 300, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 400, base.Add(-2 * time.Hour)})

				first, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 2})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(tieHigh), first[0].ID)
				assert.Equal(t, mustParse(tieLow), first[1].ID)

				// 次ページ: 先頭ページ末尾行(tieLow)を境界に keyset を進める。
				// (ordered_at, id) < (base, tieLow) のため同一 ordered_at の tieHigh は除外され mid → old が返る。
				last := first[len(first)-1]
				second, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:          2,
					AfterOrderedAt: &last.OrderedAt,
					AfterID:        &last.ID,
				})
				require.NoError(t, err)
				require.Len(t, second, 2)
				assert.Equal(t, mustParse(mid), second[0].ID)
				assert.Equal(t, mustParse(old), second[1].ID)
			})
		})

		t.Run("afterの境界がtieペアの先頭行の場合、同一ordered_atのもう一方が次ページ先頭に来る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{tieLow, owner, statusCompletedID, 200, base})

				orderedAt := base
				id := mustParse(tieHigh)
				page, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:          10,
					AfterOrderedAt: &orderedAt,
					AfterID:        &id,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(tieLow), page[0].ID)
			})
		})

		t.Run("別ユーザーの購入は所有権フィルタで返らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertFeedUser(ctx, t, testDB, other)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, other, statusCompletedID, 100, base})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("続きのページでも別ユーザーの購入は返らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertFeedUser(ctx, t, testDB, other)
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 100, base.Add(-2 * time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, other, statusCompletedID, 200, base.Add(-time.Hour)})

				cursorAt := base
				cursorID := mustParse(tieHigh)
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit: 10, AfterOrderedAt: &cursorAt, AfterID: &cursorID,
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(mid), got[0].ID)
			})
		})

		t.Run("先頭ページで期間外に注文された購入は返らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 300, base.Add(-24 * time.Hour)})

				// 半開区間 [base-1h, base+1h) は base の 1 件だけを含む。
				after := base.Add(-time.Hour)
				before := base.Add(time.Hour)
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:  10,
					Window: mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(tieHigh), got[0].ID)
			})
		})

		t.Run("afterページでも期間の絞り込みが効く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 300, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 400, base.Add(-24 * time.Hour)})

				// keyset 境界は tieHigh。期間を [base-2h, base+1h) に絞ると old は範囲外で mid だけが残る。
				orderedAt := base
				id := mustParse(tieHigh)
				after := base.Add(-2 * time.Hour)
				before := base.Add(time.Hour)
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:          10,
					AfterOrderedAt: &orderedAt,
					AfterID:        &id,
					Window:         mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(mid), got[0].ID)
			})
		})

		t.Run("下限だけを指定した場合はその瞬時以降だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 400, base.Add(-24 * time.Hour)})

				// 下限ちょうどの行を置くことで >= が > に化けた場合もここが赤くなる。
				after := base.Add(-time.Hour)
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, after})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:  10,
					Window: mustWindow(t, timewindow.Bounds{After: &after}),
				})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(tieHigh), got[0].ID)
				assert.Equal(t, mustParse(mid), got[1].ID)
			})
		})

		t.Run("上限だけを指定した場合はその瞬時より前だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 400, base.Add(-24 * time.Hour)})

				// 上限ちょうどの行を置くことで < が <= に化けた場合もここが赤くなる。
				before := base.Add(-time.Hour)
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, before})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:  10,
					Window: mustWindow(t, timewindow.Bounds{Before: &before}),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(old), got[0].ID)
			})
		})

		t.Run("ステータスの指定に一致する購入だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour)})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:       10,
					StatusCodes: []int16{statusUnprocessedCode},
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(mid), got[0].ID)
			})
		})

		t.Run("ステータスを指定しない場合は全ステータスが対象になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour)})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Len(t, got, 2)
			})
		})

		t.Run("既知でないステータスコードの指定は0件になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:       10,
					StatusCodes: []int16{unknownStatusCode},
				})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("statusが購入ごとにマスタ名称で解決され金額とコードも一致して返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 176500, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusUnprocessedID, 500, base.Add(-time.Hour)})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(statusCompletedID), got[0].StatusID)
				assert.Equal(t, statusCompletedName, got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusCompleted.Code(), got[0].StatusCode)
				assert.Equal(t, 176500, got[0].TotalAmount)
				assert.Equal(t, "code-"+tieHigh, got[0].Code)
				assert.Equal(t, mustParse(statusUnprocessedID), got[1].StatusID)
				assert.Equal(t, statusUnprocessedName, got[1].StatusName)
				assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got[1].StatusCode)
			})
		})

		t.Run("明細が1件の購入は先頭商品名を返しitemCountが1になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				// insertPurchase が既定商品の明細を 1 件だけ伴わせる。
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 176500, base})

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, defaultProductName, got[0].FirstItemName)
				assert.Equal(t, 1, got[0].ItemCount)
			})
		})

		t.Run("明細が複数の購入は明細IDの先頭の商品名と行数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 176500, base})

				// 既定明細（先頭）の後ろへ 2 件足す。先頭商品名は既定商品のままで、点数だけが 3 になる。
				secondProduct := "ffffffff-3333-4000-8000-000000000002"
				thirdProduct := "ffffffff-3333-4000-8000-000000000003"
				insertFeedProduct(ctx, t, testDB, secondProduct, "モバイルバッテリー")
				insertFeedProduct(ctx, t, testDB, thirdProduct, "USB-C ケーブル")
				detailSeq++
				insertPurchaseDetail(ctx, t, testDB, tieHigh, secondProduct, detailSeq)
				detailSeq++
				insertPurchaseDetail(ctx, t, testDB, tieHigh, thirdProduct, detailSeq)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, defaultProductName, got[0].FirstItemName)
				assert.Equal(t, 3, got[0].ItemCount)
			})
		})

		t.Run("複数購入の要約が購入ごとに解決される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 300, base.Add(-time.Hour)})

				extraProduct := "ffffffff-3333-4000-8000-000000000004"
				insertFeedProduct(ctx, t, testDB, extraProduct, "スマホスタンド")
				detailSeq++
				insertPurchaseDetail(ctx, t, testDB, tieHigh, extraProduct, detailSeq)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, 2, got[0].ItemCount)
				assert.Equal(t, 1, got[1].ItemCount)
				assert.Equal(t, defaultProductName, got[0].FirstItemName)
				assert.Equal(t, defaultProductName, got[1].FirstItemName)
			})
		})

		t.Run("購入ゼロのユーザーは空一覧になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("商品の指定は同じ商品の明細が複数あっても購入を1件として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 300, base.Add(-2 * time.Hour)})
				wanted := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, testDB, wanted, "絞り込む商品")
				detailSeq += 4
				insertPurchaseDetail(ctx, t, testDB, tieHigh, wanted, detailSeq)
				insertPurchaseDetail(ctx, t, testDB, tieHigh, wanted, detailSeq-1)
				insertPurchaseDetail(ctx, t, testDB, old, wanted, detailSeq-2)
				insertPurchaseDetail(ctx, t, testDB, old, wanted, detailSeq-3)
				productID := mustParse(wanted)

				first, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10, ProductID: &productID})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(tieHigh), first[0].ID)
				assert.Equal(t, 3, first[0].ItemCount)
				assert.Equal(t, mustParse(old), first[1].ID)

				next, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit: 10, ProductID: &productID, AfterOrderedAt: &first[0].OrderedAt, AfterID: &first[0].ID,
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(old), next[0].ID)
			})
		})

		t.Run("ステータス一覧が空でもnilでも絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour)})

				first, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10, StatusCodes: []int16{}})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(tieHigh), first[0].ID)
				assert.Equal(t, mustParse(mid), first[1].ID)

				orderedAt, id := base, mustParse(tieHigh)
				next, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{}, AfterOrderedAt: &orderedAt, AfterID: &id,
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(mid), next[0].ID)

				unfiltered, err := svc.FindFeedByUserID(
					ctx,
					mustParse(owner),
					query.ListFeedParams{Limit: 10, AfterOrderedAt: &orderedAt, AfterID: &id},
				)
				require.NoError(t, err)
				require.Len(t, unfiltered, 1)
				assert.Equal(t, mustParse(mid), unfiltered[0].ID)
			})
		})

		t.Run("続きのページでもステータスの指定に一致する購入だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 300, base.Add(-2 * time.Hour)})

				orderedAt, id := base, mustParse(tieHigh)
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{statusCompletedCode}, AfterOrderedAt: &orderedAt, AfterID: &id,
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(old), got[0].ID)
			})
		})

		t.Run("上限が0なら先頭も続きも空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, base.Add(-time.Hour)})

				first, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 0})
				require.NoError(t, err)
				assert.Empty(t, first)

				orderedAt, id := base, mustParse(tieHigh)
				next, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 0, AfterOrderedAt: &orderedAt, AfterID: &id})
				require.NoError(t, err)
				assert.Empty(t, next)
			})
		})

		t.Run("keyset境界が片方だけ指定された場合は先頭ページとして扱う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, base.Add(-time.Hour)})

				orderedAt, id := base, mustParse(tieHigh)
				onlyTime, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10, AfterOrderedAt: &orderedAt})
				require.NoError(t, err)
				assert.Len(t, onlyTime, 2)

				onlyID, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10, AfterID: &id})
				require.NoError(t, err)
				assert.Len(t, onlyID, 2)
			})
		})

		t.Run("続きのページでも期間は下限を含み上限を含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{mid, owner, statusCompletedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{old, owner, statusCompletedID, 300, base.Add(-2 * time.Hour)})

				cursorAt := base.Add(time.Hour)
				cursorID := mustParse(tieHigh)
				after, before := base.Add(-time.Hour), base
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:          10,
					AfterOrderedAt: &cursorAt,
					AfterID:        &cursorID,
					Window:         mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(mid), got[0].ID)
			})
		})

		t.Run("先頭の商品名は明細を足した順でなく明細IDの順で決まる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{tieHigh, owner, statusCompletedID, 100, base})

				// 既定の明細より小さい ID の明細を、後から足す。
				firstProduct := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, testDB, firstProduct, "ノートPCスタンド")
				insertPurchaseDetail(ctx, t, testDB, tieHigh, firstProduct, 0)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "ノートPCスタンド", got[0].FirstItemName)
				assert.Equal(t, 2, got[0].ItemCount)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭ページでlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: -1})
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("afterカーソル指定でlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				orderedAt := base
				id := mustParse(tieHigh)
				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit:          -1,
					AfterOrderedAt: &orderedAt,
					AfterID:        &id,
				})
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})
	})
}

func Test_service_FindFeedAll(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	svc := &service{tracer: lt, db: testDB}

	// seed データより必ず後ろ（新しい）に来るよう十分未来を基準にする。
	base := time.Date(2099, time.June, 1, 0, 0, 0, 0, time.UTC)

	// 母集団が所有権で閉じないことを見るため、購入者を 2 人置く。
	userA := "ffffffff-5555-4000-8000-000000000001"
	userB := "ffffffff-5555-4000-8000-000000000002"

	// ordered_at は newer > older。同一 ordered_at の tie は id 降順で並ぶ。
	newer := "ffffffff-6666-4000-8000-000000000002"
	older := "ffffffff-6666-4000-8000-000000000001"
	oldest := "ffffffff-6666-4000-8000-000000000003"

	mustParse := func(s string) uuid.UUID {
		id, err := uuid.Parse(s)
		require.NoError(t, err)
		return id
	}

	// 母集団が所有権で閉じないため、seed の購入も対象に入る。fixture だけを見るには期間で切り出す必要があり、
	// base は seed より十分未来にとってあるので下限 1 つで足りる。
	isolate := func(t *testing.T) timewindow.Window {
		t.Helper()
		after := base.Add(-3 * time.Hour)
		return mustWindow(t, timewindow.Bounds{After: &after})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入者を問わず購入がkeyset安定順に返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base.Add(-time.Hour)})

				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(newer), got[0].ID)
				assert.Equal(t, mustParse(older), got[1].ID)
			})
		})

		t.Run("afterカーソルで境界より過去の購入を購入者を問わず返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base.Add(-time.Hour)})

				orderedAt := base
				id := mustParse(newer)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit:          10,
					AfterOrderedAt: &orderedAt,
					AfterID:        &id,
					Window:         isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID)
			})
		})

		t.Run("期間の絞り込みが所有権で閉じる読み取りと同じく効く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, userB, statusCompletedID, 300, base.Add(-24 * time.Hour)})

				// 半開区間 [base-1h, base+1h) は base の 1 件だけを含む。
				after := base.Add(-time.Hour)
				before := base.Add(time.Hour)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit:  10,
					Window: mustWindow(t, timewindow.Bounds{After: &after, Before: &before}),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(newer), got[0].ID)
			})
		})

		t.Run("ステータスの指定に一致する購入だけを購入者を問わず返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusUnprocessedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base.Add(-time.Hour)})

				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit:       10,
					StatusCodes: []int16{statusCompletedCode},
					Window:      isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(older), got[0].ID)
			})
		})

		t.Run("keyset境界が片方だけ指定された場合は先頭ページとして扱う", func(t *testing.T) {
			t.Parallel()

			// 境界は (ordered_at, id) の対で意味を持つため、片方だけでは keyset を進められない。
			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusCompletedID, 200, base.Add(-time.Hour)})

				orderedAt := base
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit:          10,
					AfterOrderedAt: &orderedAt,
					AfterID:        nil,
					Window:         isolate(t),
				})
				require.NoError(t, err)
				// 境界が効いていれば newer は落ちる。先頭ページ扱いなので 2 件とも返る。
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(newer), got[0].ID)
			})
		})

		t.Run("statusと明細の要約が所有権で閉じる読み取りと同じ形で解決される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 176500, base})

				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(statusCompletedID), got[0].StatusID)
				assert.Equal(t, statusCompletedName, got[0].StatusName)
				assert.Equal(t, domainpurchase.StatusCompleted.Code(), got[0].StatusCode)
				assert.Equal(t, 176500, got[0].TotalAmount)
				assert.Equal(t, "code-"+newer, got[0].Code)
				assert.Equal(t, defaultProductName, got[0].FirstItemName)
				assert.Equal(t, 1, got[0].ItemCount)
			})
		})

		t.Run("商品の指定は同じ商品の明細が複数あっても購入を1件として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusCompletedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, userA, statusCompletedID, 300, base.Add(-2 * time.Hour)})
				wanted := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, testDB, wanted, "絞り込む商品")
				detailSeq += 4
				insertPurchaseDetail(ctx, t, testDB, newer, wanted, detailSeq)
				insertPurchaseDetail(ctx, t, testDB, newer, wanted, detailSeq-1)
				insertPurchaseDetail(ctx, t, testDB, oldest, wanted, detailSeq-2)
				insertPurchaseDetail(ctx, t, testDB, oldest, wanted, detailSeq-3)
				productID := mustParse(wanted)

				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, ProductID: &productID, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(newer), first[0].ID)
				assert.Equal(t, 3, first[0].ItemCount)
				assert.Equal(t, mustParse(oldest), first[1].ID)

				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, ProductID: &productID, AfterOrderedAt: &first[0].OrderedAt, AfterID: &first[0].ID, Window: isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(oldest), next[0].ID)
			})
		})

		t.Run("ステータス一覧が空でもnilでも絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusUnprocessedID, 200, base.Add(-time.Hour)})

				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, StatusCodes: []int16{}, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(newer), first[0].ID)
				assert.Equal(t, mustParse(older), first[1].ID)

				orderedAt, id := base, mustParse(newer)
				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{}, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(older), next[0].ID)

				unfiltered, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, unfiltered, 1)
				assert.Equal(t, mustParse(older), unfiltered[0].ID)
			})
		})

		t.Run("続きのページでもステータスの指定に一致する購入だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusUnprocessedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, userA, statusCompletedID, 300, base.Add(-2 * time.Hour)})

				orderedAt, id := base, mustParse(newer)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{statusCompletedCode}, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(oldest), got[0].ID)
			})
		})

		t.Run("上限が0なら先頭も続きも空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusCompletedID, 200, base.Add(-time.Hour)})

				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 0, Window: isolate(t)})
				require.NoError(t, err)
				assert.Empty(t, first)

				orderedAt, id := base, mustParse(newer)
				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 0, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t)})
				require.NoError(t, err)
				assert.Empty(t, next)
			})
		})

		t.Run("先頭の商品名は明細を足した順でなく明細IDの順で決まる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})

				// 既定の明細より小さい ID の明細を、後から足す。
				firstProduct := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, testDB, firstProduct, "ノートPCスタンド")
				insertPurchaseDetail(ctx, t, testDB, newer, firstProduct, 0)

				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "ノートPCスタンド", got[0].FirstItemName)
				assert.Equal(t, 2, got[0].ItemCount)
			})
		})

		t.Run("同一ordered_atの購入はidの降順で並び続きのページでも抜けない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base})
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})

				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, first, 2)
				assert.Equal(t, mustParse(newer), first[0].ID)
				assert.Equal(t, mustParse(older), first[1].ID)

				orderedAt := base
				id := mustParse(newer)
				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(older), next[0].ID)
			})
		})

		t.Run("続きのページの同一ordered_atの購入もidの降順で並ぶ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base})
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})

				cursorAt := base.Add(time.Hour)
				cursorID := mustParse(oldest)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, AfterOrderedAt: &cursorAt, AfterID: &cursorID, Window: isolate(t),
				})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(newer), got[0].ID)
				assert.Equal(t, mustParse(older), got[1].ID)
			})
		})

		t.Run("期間は先頭でも続きでも下限を含み上限を含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertFeedUser(ctx, t, testDB, userB)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userB, statusCompletedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, userA, statusCompletedID, 300, base.Add(-2 * time.Hour)})

				after, before := base.Add(-time.Hour), base
				window := mustWindow(t, timewindow.Bounds{After: &after, Before: &before})
				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, Window: window})
				require.NoError(t, err)
				require.Len(t, first, 1)
				assert.Equal(t, mustParse(older), first[0].ID)

				cursorAt := base.Add(time.Hour)
				cursorID := mustParse(newer)
				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, AfterOrderedAt: &cursorAt, AfterID: &cursorID, Window: window,
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(older), next[0].ID)
			})
		})

		t.Run("keyset境界がIDだけ指定された場合は先頭ページとして扱う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, userA)
				insertPurchase(ctx, t, testDB, feedPurchase{newer, userA, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{older, userA, statusCompletedID, 200, base.Add(-time.Hour)})

				id := mustParse(newer)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, AfterID: &id, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(newer), got[0].ID)
				assert.Equal(t, mustParse(older), got[1].ID)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭ページでlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: -1})
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("afterカーソル指定でlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				orderedAt := base
				id := mustParse(newer)
				got, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit:          -1,
					AfterOrderedAt: &orderedAt,
					AfterID:        &id,
				})
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})
	})
}

func Test_service_find(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	const (
		owner  = "ffffffff-1111-4000-8000-000000000001"
		newest = "ffffffff-2222-4000-8000-000000000001"
		middle = "ffffffff-2222-4000-8000-000000000002"
		oldest = "ffffffff-2222-4000-8000-000000000003"
	)
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	ownerID := mustParseUUID(t, owner)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細の無い購入は、ページを決めた後に除き、次の購入で補わない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{newest, owner, statusCompletedID, 100, base})
				insertPurchaseWithoutDetail(ctx, t, testDB, feedPurchase{middle, owner, statusCompletedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, owner, statusCompletedID, 300, base.Add(-2 * time.Hour)})

				got, err := svc.find(ctx, &ownerID, query.ListFeedParams{Limit: 2})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParseUUID(t, newest), got[0].ID)
			})
		})

		t.Run("上限1でも、同じ注文日時の購入をIDの降順で1件ずつめくれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				for _, id := range []string{middle, newest, oldest} {
					insertPurchase(ctx, t, testDB, feedPurchase{id, owner, statusCompletedID, 100, base})
				}

				ids := make([]string, 0, 3)
				params := query.ListFeedParams{Limit: 1}
				for range 3 {
					got, err := svc.find(ctx, &ownerID, params)
					require.NoError(t, err)
					require.Len(t, got, 1)
					ids = append(ids, got[0].ID.String())
					params.AfterOrderedAt, params.AfterID = &got[0].OrderedAt, &got[0].ID
				}
				assert.Equal(t, []string{oldest, middle, newest}, ids)
			})
		})

		t.Run("所有者・ステータス・商品・続きの位置のすべてに合う購入だけが、上限の枠を使う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const (
					other       = "ffffffff-1111-4000-8000-000000000002"
					wanted      = "ffffffff-3333-4000-8000-000000000009"
					cursor      = "ffffffff-2222-4000-8000-000000000015"
					otherOwner  = "ffffffff-2222-4000-8000-000000000014"
					otherStatus = "ffffffff-2222-4000-8000-000000000013"
					otherItem   = "ffffffff-2222-4000-8000-000000000012"
					matched     = "ffffffff-2222-4000-8000-000000000011"
				)
				insertFeedUser(ctx, t, testDB, owner)
				insertFeedUser(ctx, t, testDB, other)
				insertFeedProduct(ctx, t, testDB, wanted, "絞り込む商品")
				insertPurchase(ctx, t, testDB, feedPurchase{cursor, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{otherOwner, other, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{otherStatus, owner, statusUnprocessedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{otherItem, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{matched, owner, statusCompletedID, 100, base})
				for _, id := range []string{cursor, otherOwner, otherStatus, matched} {
					detailSeq++
					insertPurchaseDetail(ctx, t, testDB, id, wanted, detailSeq)
				}

				got, err := svc.find(ctx, &ownerID, query.ListFeedParams{
					Limit: 1, StatusCodes: []int16{statusCompletedCode}, ProductID: new(mustParseUUID(t, wanted)),
					AfterOrderedAt: &base, AfterID: new(mustParseUUID(t, cursor)),
				})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParseUUID(t, matched), got[0].ID)
			})
		})

		t.Run("同じ商品の明細が複数ある購入も、上限の枠を1件分だけ使う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{newest, owner, statusCompletedID, 100, base})
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, owner, statusCompletedID, 200, base.Add(-time.Hour)})
				detailSeq++
				insertPurchaseDetail(ctx, t, testDB, newest, defaultProductID, detailSeq)

				got, err := svc.find(ctx, &ownerID, query.ListFeedParams{Limit: 2, ProductID: new(mustParseUUID(t, defaultProductID))})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParseUUID(t, oldest), got[1].ID)
			})
		})

		t.Run("条件が1つも無ければ、すべての利用者の購入から新しい順に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const other = "ffffffff-1111-4000-8000-000000000002"
				insertFeedUser(ctx, t, testDB, owner)
				insertFeedUser(ctx, t, testDB, other)
				insertPurchase(ctx, t, testDB, feedPurchase{oldest, other, statusUnprocessedID, 200, base.Add(-time.Hour)})
				insertPurchase(ctx, t, testDB, feedPurchase{newest, owner, statusCompletedID, 100, base})

				got, err := svc.find(ctx, nil, query.ListFeedParams{Limit: 2})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParseUUID(t, newest), got[0].ID)
				assert.Equal(t, mustParseUUID(t, oldest), got[1].ID)
			})
		})

		t.Run("商品の指定はページを選ぶだけで、先頭の商品と件数はすべての明細から求める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const wanted = "ffffffff-3333-4000-8000-000000000009"
				insertFeedUser(ctx, t, testDB, owner)
				insertPurchase(ctx, t, testDB, feedPurchase{newest, owner, statusCompletedID, 100, base})
				insertFeedProduct(ctx, t, testDB, wanted, "絞り込む商品")
				detailSeq++
				insertPurchaseDetail(ctx, t, testDB, newest, wanted, detailSeq)

				got, err := svc.find(ctx, &ownerID, query.ListFeedParams{Limit: 10, ProductID: new(mustParseUUID(t, wanted))})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, defaultProductName, got[0].FirstItemName)
				assert.Equal(t, 2, got[0].ItemCount)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			got, err := svc.find(canceledContext(t), nil, query.ListFeedParams{Limit: 1})
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func insertConditionPurchases(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
	t.Helper()
	insertFeedUser(ctx, t, db, conditionOwner)
	insertFeedUser(ctx, t, db, conditionOther)
	insertPurchase(ctx, t, db, feedPurchase{conditionLow, conditionOwner, statusCompletedID, 100, conditionBase})
	insertPurchase(ctx, t, db, feedPurchase{conditionHigh, conditionOwner, statusCompletedID, 200, conditionBase})
	insertPurchase(ctx, t, db, feedPurchase{conditionOld, conditionOther, statusUnprocessedID, 300, conditionBase.Add(-time.Hour)})
	insertFeedProduct(ctx, t, db, conditionExtra, "絞り込む商品")
	detailSeq += 2
	insertPurchaseDetail(ctx, t, db, conditionOld, conditionExtra, detailSeq-1)
	insertPurchaseDetail(ctx, t, db, conditionOld, conditionExtra, detailSeq)
}

func conditionIDs(t *testing.T) []uuid.UUID {
	t.Helper()
	return []uuid.UUID{mustParseUUID(t, conditionLow), mustParseUUID(t, conditionHigh), mustParseUUID(t, conditionOld)}
}

func Test_selected(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, userID *uuid.UUID, statusCodes []int16, productID *uuid.UUID) []string {
		t.Helper()
		var got []string
		txm.WithinTx(func(ctx context.Context) {
			insertConditionPurchases(ctx, t, testDB)
			q := daoquery.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.selected")).
				Where(q.Purchase.ID.In(conditionIDs(t)...)).
				Where(selected(q, ctx, userID, statusCodes, productID)...).
				Order(q.Purchase.ID).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				got = append(got, row.ID.String())
			}
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてnilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh, conditionOld}, matched(t, nil, nil, nil))
		})

		t.Run("所有者の購入だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh}, matched(t, new(mustParseUUID(t, conditionOwner)), nil, nil))
		})

		t.Run("どれかのステータスに合う購入だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionOld}, matched(t, nil, []int16{statusUnprocessedCode, unknownStatusCode}, nil))
		})

		t.Run("ステータスを複数指定すると、どちらかに合う購入を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{conditionLow, conditionHigh, conditionOld},
				matched(t, nil, []int16{statusCompletedCode, statusUnprocessedCode}, nil),
			)
		})

		t.Run("空のステータスの並びなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh, conditionOld}, matched(t, nil, []int16{}, nil))
		})

		t.Run("商品の明細を持つ購入だけを、1件ずつ残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionOld}, matched(t, nil, nil, new(mustParseUUID(t, conditionExtra))))
		})

		t.Run("複数を指定すると、すべてに合う購入だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, new(mustParseUUID(t, conditionOwner)), nil, new(mustParseUUID(t, conditionExtra))))
		})
	})
}

func Test_orderedWithin(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, after, before *time.Time) []string {
		t.Helper()
		var got []string
		txm.WithinTx(func(ctx context.Context) {
			insertConditionPurchases(ctx, t, testDB)
			q := daoquery.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.orderedwithin")).
				Where(q.Purchase.ID.In(conditionIDs(t)...)).
				Where(orderedWithin(q, after, before)...).
				Order(q.Purchase.ID).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				got = append(got, row.ID.String())
			}
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方nilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh, conditionOld}, matched(t, nil, nil))
		})

		t.Run("下限だけなら、下限ちょうどから後を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh}, matched(t, &conditionBase, nil))
		})

		t.Run("上限だけなら、上限ちょうどを含まずに前を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionOld}, matched(t, nil, &conditionBase))
		})

		t.Run("両方あれば、その間だけを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionOld}, matched(t, new(conditionBase.Add(-time.Hour)), &conditionBase))
		})
	})
}

func Test_after(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, orderedAt *time.Time, id *uuid.UUID) []string {
		t.Helper()
		var got []string
		txm.WithinTx(func(ctx context.Context) {
			insertConditionPurchases(ctx, t, testDB)
			q := daoquery.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "test.after")).
				Where(q.Purchase.ID.In(conditionIDs(t)...)).
				Where(after(q, orderedAt, id)...).
				Order(q.Purchase.ID).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				got = append(got, row.ID.String())
			}
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ注文日時ではIDが小さい購入と、それより前の購入を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionOld}, matched(t, &conditionBase, new(mustParseUUID(t, conditionHigh))))
		})

		t.Run("いちばん後の購入を渡すと1件も残さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, new(conditionBase.Add(-time.Hour)), new(mustParseUUID(t, conditionOld))))
		})

		t.Run("どちらかがnilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionLow, conditionHigh, conditionOld}, matched(t, &conditionBase, nil))
			assert.Equal(t, []string{conditionLow, conditionHigh, conditionOld}, matched(t, nil, new(mustParseUUID(t, conditionHigh))))
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(t.Context(), 0))
			require.NoError(t, checkLimit(t.Context(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(t.Context(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(canceledContext(t), -1), apperror.ErrCanceled)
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

func Test_toFeedReadModel(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入履歴フィードの行を読み取りモデルの各フィールドへ写像する", func(t *testing.T) {
			t.Parallel()

			id := mustParseUUID(t, "e3000000-0000-4000-8000-000000000001")
			statusID := mustParseUUID(t, "e3000000-0000-4000-8000-0000000000a1")
			orderedAt := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)

			purchase := model.Purchase{
				ID:          id,
				Code:        "feed-code-1",
				TotalAmount: 176500,
				OrderedAt:   orderedAt,
				StatusID:    statusID,
			}
			item := toFeedReadModel(feedRow{
				Purchase:      purchase,
				StatusCode:    statusUnprocessedCode,
				StatusName:    statusUnprocessedName,
				FirstItemName: "ワイヤレスイヤホン",
				ItemCount:     3,
			})

			assert.Equal(t, query.PurchaseFeedReadModel{
				Code:          "feed-code-1",
				TotalAmount:   176500,
				StatusID:      statusID,
				StatusCode:    domainpurchase.StatusUnprocessed.Code(),
				StatusName:    statusUnprocessedName,
				FirstItemName: "ワイヤレスイヤホン",
				ItemCount:     3,
				OrderedAt:     orderedAt,
				ID:            id,
			}, item)
		})
	})
}

// mustParseUUID は、テスト定数の UUID 文字列を解決するヘルパーです。
func mustParseUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

func Test_toFeedReadModels(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の並びを保って読み取りモデルへ写す", func(t *testing.T) {
			t.Parallel()

			orderedAt := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
			purchase := model.Purchase{
				Code:        "feed-code-1",
				TotalAmount: 176500,
				OrderedAt:   orderedAt,
			}
			row := feedRow{
				Purchase:      purchase,
				StatusCode:    statusUnprocessedCode,
				StatusName:    statusUnprocessedName,
				FirstItemName: defaultProductName,
				ItemCount:     1,
			}
			second := row
			second.Code = "feed-code-2"

			got := toFeedReadModels([]feedRow{row, second})

			require.Len(t, got, 2)
			assert.Equal(t, "feed-code-1", got[0].Code)
			assert.Equal(t, "feed-code-2", got[1].Code)
			assert.Equal(t, domainpurchase.StatusUnprocessed.Code(), got[0].StatusCode)
			assert.Equal(t, defaultProductName, got[0].FirstItemName)
		})

		t.Run("行が空の場合は空スライスを返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, toFeedReadModels(nil))
		})
	})
}
