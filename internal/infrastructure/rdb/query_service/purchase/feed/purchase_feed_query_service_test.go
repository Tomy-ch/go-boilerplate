package feed

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	// defaultProductID / defaultProductName は、要約を検証しないケースが使う既定の商品です。
	defaultProductID   = "ffffffff-3333-4000-8000-000000000001"
	defaultProductName = "ワイヤレスイヤホン"
	// statusUnprocessedCode は、purchase_statuses.code（SMALLINT）と同じ幅で「未処理」を表す値です。
	statusUnprocessedCode int16 = 1
	// statusCompletedCode は、同じ幅で「完了」を表す値です。ステータス絞り込みの検証に用います。
	statusCompletedCode int16 = 5
	// unknownStatusCode は、購入ステータスマスタに存在しないコードです。既知でない指定の扱いの検証に用います。
	unknownStatusCode int16 = 99
)

// detailSeq は、insertPurchaseDetail が採番する明細 ID を一意に保つための連番です。
// テストは WithinTx で直列化されるため、単純な加算で足ります。
var detailSeq int

// insertFeedUser は、購入の FK 制約（user_id → users.id）を満たすためのユーザーを挿入するヘルパーです。
func insertFeedUser(ctx context.Context, t *testing.T, db driver.DBTX, id string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO users "+
			"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, created_at, updated_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW())",
		id,
		"Feed",
		"User",
		"feed-"+id+"@example.com",
		"0000000000",
		"a03aaec4-3bd6-4bfb-8e47-2fbfa026d344", // 既存 seed の都道府県ID
		"City",
		"Street",
		"000-0000",
	)
	require.NoError(t, err)
}

// insertFeedProduct は、明細から結合される商品を挿入するヘルパーです。
func insertFeedProduct(ctx context.Context, t *testing.T, db driver.DBTX, id, name string) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO products "+
			"(id, name, description, price, quantity, stock_warning_threshold, status_id, category_id, published_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW()) ON CONFLICT (id) DO NOTHING",
		id, name, nil, 80000, 20, nil, seedStatusInStock, seedCategory,
	)
	require.NoError(t, err)
}

// insertPurchaseDetail は、購入へ明細を 1 件足すヘルパーです。明細 ID は seq の昇順で並ぶよう組み立てるため、
// 先頭商品（明細 ID 昇順の先頭）がどれになるかを呼び出し側が決められます。
func insertPurchaseDetail(ctx context.Context, t *testing.T, db driver.DBTX, purchaseID, productID string, seq int) {
	t.Helper()
	detailID := fmt.Sprintf("ffffffff-4444-4000-8000-%012d", seq)
	_, err := db.Exec(ctx,
		"INSERT INTO purchase_details (id, purchase_id, product_id, quantity, unit_price) VALUES ($1,$2,$3,$4,$5)",
		detailID, purchaseID, productID, 2, 80000,
	)
	require.NoError(t, err)
}

// insertPurchase は、keyset 検証用に user_id / ordered_at / id / status_id / total_amount を明示した購入を挿入します。
// 一覧は明細の要約を INNER LATERAL で解決するため、購入は必ず明細を 1 件伴います
// （明細を持たない購入は購入集約の不変条件により存在しません）。
func insertPurchase(ctx context.Context, t *testing.T, db driver.DBTX, id, userID, statusID string, total int64, orderedAt time.Time) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO purchases "+
			"(id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, created_at, updated_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW())",
		id,
		"code-"+id,
		userID,
		statusID,
		total,
		0,
		0,
		total,
		orderedAt,
	)
	require.NoError(t, err)

	insertFeedProduct(ctx, t, db, defaultProductID, defaultProductName)
	detailSeq++
	insertPurchaseDetail(ctx, t, db, id, defaultProductID, detailSeq)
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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, tieLow, owner, statusCompletedID, 200, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 300, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 400, base.Add(-2*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, tieLow, owner, statusCompletedID, 200, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertFeedUser(ctx, t, drv, other)
				insertPurchase(ctx, t, drv, tieHigh, other, statusCompletedID, 100, base)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("続きのページでも別ユーザーの購入は返らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertFeedUser(ctx, t, drv, other)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 100, base.Add(-2*time.Hour))
				insertPurchase(ctx, t, drv, old, other, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 300, base.Add(-24*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 300, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 400, base.Add(-24*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 400, base.Add(-24*time.Hour))

				// 下限ちょうどの行を置くことで >= が > に化けた場合もここが赤くなる。
				after := base.Add(-time.Hour)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, after)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 400, base.Add(-24*time.Hour))

				// 上限ちょうどの行を置くことで < が <= に化けた場合もここが赤くなる。
				before := base.Add(-time.Hour)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, before)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour))

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Len(t, got, 2)
			})
		})

		t.Run("既知でないステータスコードの指定は0件になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 176500, base)
				insertPurchase(ctx, t, drv, mid, owner, statusUnprocessedID, 500, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				// insertPurchase が既定商品の明細を 1 件だけ伴わせる。
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 176500, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 176500, base)

				// 既定明細（先頭）の後ろへ 2 件足す。先頭商品名は既定商品のままで、点数だけが 3 になる。
				secondProduct := "ffffffff-3333-4000-8000-000000000002"
				thirdProduct := "ffffffff-3333-4000-8000-000000000003"
				insertFeedProduct(ctx, t, drv, secondProduct, "モバイルバッテリー")
				insertFeedProduct(ctx, t, drv, thirdProduct, "USB-C ケーブル")
				detailSeq++
				insertPurchaseDetail(ctx, t, drv, tieHigh, secondProduct, detailSeq)
				detailSeq++
				insertPurchaseDetail(ctx, t, drv, tieHigh, thirdProduct, detailSeq)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 300, base.Add(-time.Hour))

				extraProduct := "ffffffff-3333-4000-8000-000000000004"
				insertFeedProduct(ctx, t, drv, extraProduct, "スマホスタンド")
				detailSeq++
				insertPurchaseDetail(ctx, t, drv, tieHigh, extraProduct, detailSeq)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)

				got, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("商品の指定は同じ商品の明細が複数あっても購入を1件として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 300, base.Add(-2*time.Hour))
				wanted := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, drv, wanted, "絞り込む商品")
				detailSeq += 4
				insertPurchaseDetail(ctx, t, drv, tieHigh, wanted, detailSeq)
				insertPurchaseDetail(ctx, t, drv, tieHigh, wanted, detailSeq-1)
				insertPurchaseDetail(ctx, t, drv, old, wanted, detailSeq-2)
				insertPurchaseDetail(ctx, t, drv, old, wanted, detailSeq-3)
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

		t.Run("空のステータス一覧は0件になりnilは絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour))

				first, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{Limit: 10, StatusCodes: []int16{}})
				require.NoError(t, err)
				assert.Empty(t, first)

				orderedAt, id := base, mustParse(tieHigh)
				next, err := svc.FindFeedByUserID(ctx, mustParse(owner), query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{}, AfterOrderedAt: &orderedAt, AfterID: &id,
				})
				require.NoError(t, err)
				assert.Empty(t, next)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusUnprocessedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 300, base.Add(-2*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, mid, owner, statusCompletedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, old, owner, statusCompletedID, 300, base.Add(-2*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, owner)
				insertPurchase(ctx, t, drv, tieHigh, owner, statusCompletedID, 100, base)

				// 既定の明細より小さい ID の明細を、後から足す。
				firstProduct := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, drv, firstProduct, "ノートPCスタンド")
				insertPurchaseDetail(ctx, t, drv, tieHigh, firstProduct, 0)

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
				// 負数 LIMIT は PostgreSQL の 2201W（map 未定義）となり ErrInternal へ写像される。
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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, oldest, userB, statusCompletedID, 300, base.Add(-24*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, newer, userA, statusUnprocessedID, 100, base)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 176500, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusCompletedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, oldest, userA, statusCompletedID, 300, base.Add(-2*time.Hour))
				wanted := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, drv, wanted, "絞り込む商品")
				detailSeq += 4
				insertPurchaseDetail(ctx, t, drv, newer, wanted, detailSeq)
				insertPurchaseDetail(ctx, t, drv, newer, wanted, detailSeq-1)
				insertPurchaseDetail(ctx, t, drv, oldest, wanted, detailSeq-2)
				insertPurchaseDetail(ctx, t, drv, oldest, wanted, detailSeq-3)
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

		t.Run("空のステータス一覧は0件になりnilは絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusUnprocessedID, 200, base.Add(-time.Hour))

				first, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, StatusCodes: []int16{}, Window: isolate(t)})
				require.NoError(t, err)
				assert.Empty(t, first)

				orderedAt, id := base, mustParse(newer)
				next, err := svc.FindFeedAll(ctx, query.ListFeedParams{
					Limit: 10, StatusCodes: []int16{}, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t),
				})
				require.NoError(t, err)
				assert.Empty(t, next)

				unfiltered, err := svc.FindFeedAll(ctx, query.ListFeedParams{Limit: 10, AfterOrderedAt: &orderedAt, AfterID: &id, Window: isolate(t)})
				require.NoError(t, err)
				require.Len(t, unfiltered, 1)
				assert.Equal(t, mustParse(older), unfiltered[0].ID)
			})
		})

		t.Run("続きのページでもステータスの指定に一致する購入だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusUnprocessedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, oldest, userA, statusCompletedID, 300, base.Add(-2*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusCompletedID, 200, base.Add(-time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)

				// 既定の明細より小さい ID の明細を、後から足す。
				firstProduct := "ffffffff-3333-4000-8000-000000000009"
				insertFeedProduct(ctx, t, drv, firstProduct, "ノートPCスタンド")
				insertPurchaseDetail(ctx, t, drv, newer, firstProduct, 0)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertFeedUser(ctx, t, drv, userB)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userB, statusCompletedID, 200, base.Add(-time.Hour))
				insertPurchase(ctx, t, drv, oldest, userA, statusCompletedID, 300, base.Add(-2*time.Hour))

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
				drv := driver.New(ctx, testDB)
				insertFeedUser(ctx, t, drv, userA)
				insertPurchase(ctx, t, drv, newer, userA, statusCompletedID, 100, base)
				insertPurchase(ctx, t, drv, older, userA, statusCompletedID, 200, base.Add(-time.Hour))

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

			item := toFeedReadModel(feedRow{
				ID:            id,
				Code:          "feed-code-1",
				TotalAmount:   176500,
				OrderedAt:     orderedAt,
				StatusID:      statusID,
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
			row := feedRow{
				Code:          "feed-code-1",
				TotalAmount:   176500,
				OrderedAt:     orderedAt,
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
