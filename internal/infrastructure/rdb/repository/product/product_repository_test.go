package product

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/lexicon/money"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed に含まれるカテゴリ / ステータス ID（FK 制約を満たすために使用）。
const (
	categoryElectronics = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	categoryBooks       = "b39be992-fe5a-4b4c-9f98-e695f0f5101e"
	categoryClothes     = "3a60c501-7049-4a63-bfd3-bf34555f3aec"
	statusInStock       = "093170fb-83a2-4864-a2b3-53236eaf3597"
	statusOutOfStock    = "f33654fe-1041-498d-be18-3a1384c10df4"
	// 上の ID に対応する code。code 絞り込みは ID ではなくこちらを指定します。
	categoryCodeElectronics int16 = 1
	categoryCodeBooks       int16 = 2
	statusCodeInStock       int16 = 1
	statusCodeOutOfStock    int16 = 2
	// maxCategoryCode は、どのマスタ行にも割り当たっていない code です（絞り込みが 0 件になる側の確認用）。
	maxCategoryCode int16 = 32767
	// probeKeyword は、seed データと隔離してテスト挿入行のみを対象化するための一意なキーワードです。
	probeKeyword = "KEYSETPROBE563"
	// probeProductPrice は、insertProductAt が挿入する商品の価格。価格での絞り込みを検証する
	// テストが同じ値をフィルタへ渡すため、固定値にしている。
	probeProductPrice = 1000

	rowLockedTablesSQL = `SELECT c.relname::text
		FROM pg_locks AS l
		INNER JOIN pg_class AS c ON c.oid = l.relation
		WHERE l.pid = pg_backend_pid() AND l.mode = 'RowShareLock' AND c.relkind = 'r'
		ORDER BY c.relname`
	readMasterTablesSQL = `SELECT DISTINCT c.relname::text
		FROM pg_locks AS l
		INNER JOIN pg_class AS c ON c.oid = l.relation
		WHERE l.pid = pg_backend_pid()
			AND l.relation IN ('product_statuses'::regclass, 'product_categories'::regclass)`
	requiredMastersSQL = `SELECT COUNT(*)
		FROM pg_attribute AS a
		INNER JOIN pg_constraint AS c ON c.conrelid = a.attrelid AND c.conkey = ARRAY[a.attnum]
		WHERE a.attrelid = 'products'::regclass
			AND a.attnotnull
			AND c.contype = 'f'
			AND c.convalidated
			AND (a.attname, c.confrelid) IN (
				('status_id', 'product_statuses'::regclass),
				('category_id', 'product_categories'::regclass)
			)`
)

// testCreatedAt は、テスト用の商品の登録日時です。公開日時と取り違えを検出できるよう異なる値にします。
var testCreatedAt = time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)

// batchProductFetch は、ID 集合から商品をまとめて取得する Repository メソッドの形です。
type batchProductFetch func(ctx context.Context, ids []uuid.UUID) (domainproduct.Products, error)

func insertProduct(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	id, name string, description *string, price int, statusID, categoryID string, publishedAt *time.Time,
) {
	t.Helper()
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: mustParse(t, id), Name: name, Description: description, Price: decimal.FromInt(int64(price)), Quantity: 10,
		StatusID: mustParse(t, statusID), CategoryID: mustParse(t, categoryID), PublishedAt: publishedAt,
	})
}

// tx の中で挿入した商品では、外部キーの確認も状態とカテゴリの行をロックするので、ロックの検証に使えません。
func seededProductID(ctx context.Context, t *testing.T, db driver.DatabaseDriver) uuid.UUID {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_take_seeded")).Order(q.Product.ID).Take()
	require.NoError(t, err)
	return row.ID
}

// rowLockedTables は、この接続が RowShareLock を持つ表の名前を返します。
func rowLockedTables(ctx context.Context, t *testing.T, db driver.DatabaseDriver) []string {
	t.Helper()
	tables := []string{}
	require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "product.test_row_locked_tables"), db).Raw(rowLockedTablesSQL).Scan(&tables).Error)
	return tables
}

func takeProductRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) model.Product {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_take")).Where(q.Product.ID.Eq(id)).Take()
	require.NoError(t, err)

	row.CreatedAt, row.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	if row.PublishedAt != nil {
		row.PublishedAt = new(row.PublishedAt.UTC())
	}
	if row.DiscontinuedAt != nil {
		row.DiscontinuedAt = new(row.DiscontinuedAt.UTC())
	}

	return *row
}

func findAllProductRows(ctx context.Context, t *testing.T, db driver.DatabaseDriver) []*model.Product {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_find_all")).Order(q.Product.ID).Find()
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	return rows
}

func setVersion(ctx context.Context, t *testing.T, db driver.DatabaseDriver, version int32, ids ...uuid.UUID) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	result, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_set_version")).
		Where(q.Product.ID.In(ids...)).
		UpdateSimple(q.Product.LockVersion.Value(version))
	require.NoError(t, err)
	require.Equal(t, int64(len(ids)), result.RowsAffected)
}

func setQuantity(ctx context.Context, t *testing.T, db driver.DatabaseDriver, quantity int32, ids ...string) {
	t.Helper()
	parsed := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		parsed[i] = mustParse(t, id)
	}
	q := query.Use(driver.Gorm(ctx, db))
	result, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_set_quantity")).
		Where(q.Product.ID.In(parsed...)).
		UpdateSimple(q.Product.Quantity.Value(quantity))
	require.NoError(t, err)
	require.Equal(t, int64(len(ids)), result.RowsAffected)
}

func deleteProduct(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_delete")).Where(q.Product.ID.Eq(id)).Delete()
	return err
}

func requireTransactionTime(ctx context.Context, t *testing.T, db driver.DatabaseDriver) time.Time {
	t.Helper()
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	return now.UTC()
}

func assertDistinctRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, version int32) {
	t.Helper()
	columns, err := testkit.ColumnNames(ctx, db, model.TableNameProduct)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"id", "name", "description", "price", "quantity", "stock_warning_threshold", "status_id", "category_id",
		"published_at", "discontinued_at", "lock_version", "created_at", "updated_at",
	}, columns)

	got := takeProductRow(ctx, t, db, id)
	assert.Equal(t, "2500.75", got.Price.String())
	assert.Equal(t, model.Product{
		ID:                    id,
		Name:                  "列の確認の商品",
		Description:           new("列の確認の説明"),
		Price:                 got.Price,
		Quantity:              7,
		StockWarningThreshold: new(int32(3)),
		StatusID:              mustParse(t, statusOutOfStock),
		CategoryID:            mustParse(t, categoryBooks),
		PublishedAt:           new(time.Date(2099, time.June, 1, 2, 3, 4, 123456000, time.UTC)),
		LockVersion:           version,
		CreatedAt:             testCreatedAt,
		UpdatedAt:             got.UpdatedAt,
	}, got)
}

func assertPublication(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, wantPublishedAt, wantDiscontinuedAt *time.Time,
) {
	t.Helper()
	row := takeProductRow(ctx, t, db, id)
	assert.Equal(t, wantPublishedAt, row.PublishedAt)
	assert.Equal(t, wantDiscontinuedAt, row.DiscontinuedAt)
}

func assertZeroStock(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	row := takeProductRow(ctx, t, db, id)
	assert.Equal(t, int32(0), row.Quantity)
	assert.Equal(t, new(int32(0)), row.StockWarningThreshold)
}

// distinctAttributes は、列の取り違えを見分けられるよう、項目ごとに違う値を持つ公開中の商品の属性を返します。
func distinctAttributes(t *testing.T) domainproduct.Attributes {
	t.Helper()
	statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusOutOfStock), "在庫切れ")
	require.NoError(t, err)
	categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryBooks), "書籍")
	require.NoError(t, err)
	amount, err := decimal.Parse("2500.75")
	require.NoError(t, err)
	price, err := money.NewPrice(amount)
	require.NoError(t, err)
	return domainproduct.Attributes{
		Name:                  "列の確認の商品",
		Description:           new("列の確認の説明"),
		Price:                 price,
		Quantity:              7,
		StockWarningThreshold: new(3),
		Status:                statusRef,
		Category:              categoryRef,
		PublishedAt:           new(time.Date(2099, time.June, 1, 2, 3, 4, 123456000, time.UTC)),
	}
}

// insertProductAt は、登録日時を明示して商品を挿入します。
// 未公開込みの一覧は登録日時で並ぶため、DEFAULT now() 任せでは順序を検証できません。
func insertProductAt(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	id, name string, publishedAt *time.Time, createdAt time.Time,
) {
	t.Helper()
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: mustParse(t, id), Name: name, Price: decimal.FromInt(probeProductPrice), Quantity: 10,
		StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
		PublishedAt: publishedAt, CreatedAt: createdAt,
	})
}

// newIsolatedRepository は、tables だけがある専用スキーマにつながる repository を作ります。
func newIsolatedRepository(t *testing.T, tables ...string) *repository {
	t.Helper()

	db := testkit.NewIsolatedSchema(t, tables...).Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	return &repository{tracer: observability.NewMockInfraLayerTracer(t), db: db}
}

func requireUndefinedTable(t *testing.T, err error) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorIs(t, err, apperror.ErrInternal)
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "42P01", pgErr.Code)
}

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

func mustPriceFilter(t *testing.T) money.Price {
	t.Helper()
	price, err := money.NewPrice(decimal.FromInt(1000))
	require.NoError(t, err)
	return price
}

func insertProbeImages(ctx context.Context, t *testing.T, db driver.DatabaseDriver, probes ...searchProbe) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	for i, p := range probes {
		require.NoError(t, q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_insert_probe_image")).
			Omit(q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
			Create(&model.ProductImage{
				ID: mustParse(t, probeIDs[len(probeIDs)-1-i]), ProductID: mustParse(t, p.id), ImagePath: p.id + ".png", DisplaySort: 1,
			}))
	}
}

func assertOwnMastersAndImage(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, want searchProbe, actual *domainproduct.Product,
) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	status, err := q.ProductStatus.WithContext(driver.WithQueryName(ctx, "product.test_take_status")).
		Where(q.ProductStatus.ID.Eq(mustParse(t, want.statusID))).Take()
	require.NoError(t, err)
	category, err := q.ProductCategory.WithContext(driver.WithQueryName(ctx, "product.test_take_category")).
		Where(q.ProductCategory.ID.Eq(mustParse(t, want.categoryID))).Take()
	require.NoError(t, err)
	assert.Equal(t, status.Name, actual.Status().Name())
	assert.Equal(t, category.Name, actual.Category().Name())
	require.Len(t, actual.Images(), 1)
	assert.Equal(t, want.id+".png", actual.Images()[0].ImagePath())
}

// assertCountMasterReads は、集計後にトランザクションに残るロックから、条件ごとに参照したマスタの表名を検証します。
func assertCountMasterReads(t *testing.T, db driver.DatabaseDriver, count func(context.Context, domainproduct.SearchFilter) (int64, error)) {
	t.Helper()
	txm := testkit.NewTestTransactionRunner(t)
	readMasters := func(filter domainproduct.SearchFilter) []string {
		var tables []string
		txm.WithinTx(func(ctx context.Context) {
			_, err := count(ctx, filter)
			require.NoError(t, err)
			require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "product.test_read_master_tables"), db).
				Raw(readMasterTablesSQL).Scan(&tables).Error)
		})
		return tables
	}

	assert.Empty(t, readMasters(domainproduct.SearchFilter{}))
	assert.Empty(t, readMasters(domainproduct.SearchFilter{CategoryCodes: []int16{}, StatusCodes: []int16{}}))
	assert.Equal(t, []string{"product_categories"}, readMasters(domainproduct.SearchFilter{CategoryCodes: []int16{categoryCodeElectronics}}))
	assert.Equal(t, []string{"product_statuses"}, readMasters(domainproduct.SearchFilter{StatusCodes: []int16{statusCodeInStock}}))
}

// assertSinglePages は、1 件ずつのページが wantIDs の順に並び、その後が空になることを検証します。
// fetch は、直前の商品の続きを返します。最初のページでは nil を受け取ります。
func assertSinglePages(
	t *testing.T, wantIDs []string, fetch func(last *domainproduct.Product) (domainproduct.Products, error),
) {
	t.Helper()
	var last *domainproduct.Product
	for _, want := range wantIDs {
		page, err := fetch(last)
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, mustParse(t, want), page[0].ID())
		last = page[0]
	}

	page, err := fetch(last)
	require.NoError(t, err)
	assert.Empty(t, page)
}

func Test_repository_FindPublishedList(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	// seed より確実に新しい固定時刻。id の大小でタイブレークを検証するため tie ペアを含む。
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	tieHigh := "eeeeeeee-0000-4000-8000-000000000002"
	tieLow := "eeeeeeee-0000-4000-8000-000000000001"
	mid := "eeeeeeee-0000-4000-8000-000000000003"  // base-1h
	old := "eeeeeeee-0000-4000-8000-000000000004"  // base-2h
	null := "eeeeeeee-0000-4000-8000-000000000005" // published_at=NULL

	// insertProbeSet は、tie ペア + 2 件 + 未公開(NULL) を probeKeyword 付きで挿入します。
	insertProbeSet := func(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
		t.Helper()
		insertProduct(ctx, t, db, tieHigh, probeKeyword+"-A", nil, 1000, statusInStock, categoryElectronics, new(base))
		insertProduct(ctx, t, db, tieLow, probeKeyword+"-B", nil, 1000, statusInStock, categoryElectronics, new(base))
		insertProduct(ctx, t, db, mid, probeKeyword+"-C", nil, 1000, statusInStock, categoryElectronics, new(base.Add(-time.Hour)))
		insertProduct(ctx, t, db, old, probeKeyword+"-D", nil, 1000, statusInStock, categoryElectronics, new(base.Add(-2*time.Hour)))
		insertProduct(ctx, t, db, null, probeKeyword+"-NULL", nil, 1000, statusInStock, categoryElectronics, nil)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		assertProductImagesPreloaded(t, "product.find_published_list",
			func(ctx context.Context, repo domainproduct.Repository, keyword string, _ []uuid.UUID) (domainproduct.Products, error) {
				return repo.FindPublishedList(ctx, domainproduct.ListParams{Keyword: &keyword, Limit: 2})
			})

		t.Run("降順で先頭ページとafter境界がkeyset安定順に次ページを返し未公開行は除外される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)
				price := mustPriceFilter(t)
				quantity := int32(10)

				// 先頭ページ(limit=2): 公開日時降順・id降順で tieHigh, tieLow。
				firstPage, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:     new(probeKeyword),
					MinPrice:    &price,
					MaxPrice:    &price,
					MinQuantity: &quantity,
					MaxQuantity: &quantity,
					Limit:       2,
					Ascending:   false,
				})
				require.NoError(t, err)
				require.Len(t, firstPage, 2)
				assert.Equal(t, mustParse(t, tieHigh), firstPage[0].ID())
				assert.Equal(t, mustParse(t, tieLow), firstPage[1].ID())

				// 次ページ: 末尾行(tieLow)を境界に keyset を進めると mid → old。
				last := firstPage[len(firstPage)-1]
				secondPage, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:          new(probeKeyword),
					MinPrice:         &price,
					MaxPrice:         &price,
					MinQuantity:      &quantity,
					MaxQuantity:      &quantity,
					Limit:            2,
					Ascending:        false,
					AfterPublishedAt: last.PublishedAt(),
					AfterID:          new(last.ID()),
				})
				require.NoError(t, err)
				require.Len(t, secondPage, 2)
				assert.Equal(t, mustParse(t, mid), secondPage[0].ID())
				assert.Equal(t, mustParse(t, old), secondPage[1].ID())

				all, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:   new(probeKeyword),
					Limit:     100,
					Ascending: false,
				})
				require.NoError(t, err)
				for _, p := range all {
					assert.NotEqual(t, mustParse(t, null), p.ID())
				}
			})
		})

		t.Run("範囲条件付きの昇順で先頭ページとafter境界がkeyset安定順に次ページを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)
				price := mustPriceFilter(t)
				quantity := int32(10)

				firstPage, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:     new(probeKeyword),
					MinPrice:    &price,
					MaxPrice:    &price,
					MinQuantity: &quantity,
					MaxQuantity: &quantity,
					Limit:       2,
					Ascending:   true,
				})
				require.NoError(t, err)
				require.Len(t, firstPage, 2)
				assert.Equal(t, mustParse(t, old), firstPage[0].ID())
				assert.Equal(t, mustParse(t, mid), firstPage[1].ID())

				last := firstPage[len(firstPage)-1]
				secondPage, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:          new(probeKeyword),
					MinPrice:         &price,
					MaxPrice:         &price,
					MinQuantity:      &quantity,
					MaxQuantity:      &quantity,
					Limit:            2,
					Ascending:        true,
					AfterPublishedAt: last.PublishedAt(),
					AfterID:          new(last.ID()),
				})
				require.NoError(t, err)
				require.Len(t, secondPage, 2)
				assert.Equal(t, mustParse(t, tieLow), secondPage[0].ID())
				assert.Equal(t, mustParse(t, tieHigh), secondPage[1].ID())
			})
		})

		t.Run("category_idフィルタは該当カテゴリのみを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bookID := "eeeeeeee-0000-4000-8000-0000000000b1"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-E", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, bookID, probeKeyword+"-BOOK", nil, 1000, statusInStock, categoryBooks, new(base))

				categoryID := mustParse(t, categoryBooks)
				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword: new(probeKeyword), CategoryID: &categoryID,
					Limit:     10,
					Ascending: false,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(t, bookID), page[0].ID())
			})
		})

		t.Run("category_codesフィルタは指定したカテゴリの和集合を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bookID := "eeeeeeee-0000-4000-8000-0000000000b2"
				clothesID := "eeeeeeee-0000-4000-8000-0000000000b3"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-CE", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, bookID, probeKeyword+"-CB", nil, 1000, statusInStock, categoryBooks, new(base))
				insertProduct(ctx, t, testDB, clothesID, probeKeyword+"-CC", nil, 1000, statusInStock, categoryClothes, new(base))

				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{categoryCodeElectronics, categoryCodeBooks},
					Limit:         10,
					Ascending:     false,
				})
				require.NoError(t, err)
				require.Len(t, page, 2)

				ids := []uuid.UUID{page[0].ID(), page[1].ID()}
				assert.ElementsMatch(t, []uuid.UUID{mustParse(t, tieHigh), mustParse(t, bookID)}, ids)
			})
		})

		t.Run("空のcategory_codesは絞り込みなしとして扱う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-CZ", nil, 1000, statusInStock, categoryElectronics, new(base))

				// 非 nil の空スライスは「未指定」であり「どのコードにも一致しない」ではない。
				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{},
					Limit:         10,
					Ascending:     false,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(t, tieHigh), page[0].ID())
			})
		})

		t.Run("存在しないcategory_codeを指定した場合、0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-CN", nil, 1000, statusInStock, categoryElectronics, new(base))

				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{maxCategoryCode},
					Limit:         10,
					Ascending:     false,
				})
				require.NoError(t, err)
				assert.Empty(t, page)
			})
		})

		t.Run("status_codesフィルタは指定したステータスの和集合を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				outID := "eeeeeeee-0000-4000-8000-0000000000c2"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-SI", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, outID, probeKeyword+"-SO", nil, 1000, statusOutOfStock, categoryElectronics, new(base))

				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:     new(probeKeyword),
					StatusCodes: []int16{statusCodeInStock, statusCodeOutOfStock},
					Limit:       10,
					Ascending:   false,
				})
				require.NoError(t, err)
				require.Len(t, page, 2)

				ids := []uuid.UUID{page[0].ID(), page[1].ID()}
				assert.ElementsMatch(t, []uuid.UUID{mustParse(t, tieHigh), mustParse(t, outID)}, ids)
			})
		})

		t.Run("status_codesフィルタは指定しなかったステータスを除く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				outID := "eeeeeeee-0000-4000-8000-0000000000c3"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-SX", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, outID, probeKeyword+"-SY", nil, 1000, statusOutOfStock, categoryElectronics, new(base))

				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:     new(probeKeyword),
					StatusCodes: []int16{statusCodeOutOfStock},
					Limit:       10,
					Ascending:   false,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(t, outID), page[0].ID())
			})
		})

		t.Run("昇順・カーソル以降のページでもcode絞り込みが効く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				bookID := "eeeeeeee-0000-4000-8000-0000000000c4"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-AA", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, bookID, probeKeyword+"-AB", nil, 1000, statusInStock, categoryBooks, new(base.Add(time.Hour)))

				filter := domainproduct.SearchFilter{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{categoryCodeElectronics, categoryCodeBooks},
				}

				first, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					SearchFilter: filter, Limit: 1, Ascending: true,
				})
				require.NoError(t, err)
				require.Len(t, first, 1)
				assert.Equal(t, mustParse(t, tieHigh), first[0].ID())

				next, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					SearchFilter:     filter,
					Limit:            10,
					Ascending:        true,
					AfterPublishedAt: first[0].PublishedAt(),
					AfterID:          new(first[0].ID()),
				})
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, mustParse(t, bookID), next[0].ID())
			})
		})

		t.Run("status_idフィルタは該当ステータスのみを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				outID := "eeeeeeee-0000-4000-8000-0000000000c1"
				insertProduct(ctx, t, testDB, tieHigh, probeKeyword+"-F", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, outID, probeKeyword+"-OUT", nil, 1000, statusOutOfStock, categoryElectronics, new(base))

				statusID := mustParse(t, statusOutOfStock)
				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword: new(probeKeyword), StatusID: &statusID,
					Limit:     10,
					Ascending: false,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(t, outID), page[0].ID())
			})
		})

		t.Run("keywordは名称と説明の両方に部分一致する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				nameHit := "eeeeeeee-0000-4000-8000-0000000000d1"
				descHit := "eeeeeeee-0000-4000-8000-0000000000d2"
				// name に一致。
				insertProduct(ctx, t, testDB, nameHit, probeKeyword+"-NAME", nil, 1000, statusInStock, categoryElectronics, new(base))
				// description に一致（name は非一致）。
				insertProduct(
					ctx,
					t,
					testDB,
					descHit,
					"無関係な商品名",
					new("これは "+probeKeyword+" を含む説明"),
					1000,
					statusInStock,
					categoryElectronics,
					new(base.Add(-time.Hour)),
				)

				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:   new(probeKeyword),
					Limit:     10,
					Ascending: false,
				})
				require.NoError(t, err)
				require.Len(t, page, 2)
			})
		})

		t.Run("価格と在庫数は境界値を含む範囲で絞り込まれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				lowID := "eeeeeeee-0000-4000-8000-0000000000f1"
				matchID := "eeeeeeee-0000-4000-8000-0000000000f2"
				highID := "eeeeeeee-0000-4000-8000-0000000000f3"
				priceInQuantityOutID := "eeeeeeee-0000-4000-8000-0000000000f4"
				priceOutQuantityInID := "eeeeeeee-0000-4000-8000-0000000000f5"
				insertProduct(ctx, t, testDB, lowID, probeKeyword+"-RANGE-LOW", nil, 999, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, matchID, probeKeyword+"-RANGE-MATCH", nil, 1000, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, highID, probeKeyword+"-RANGE-HIGH", nil, 1001, statusInStock, categoryElectronics, new(base))
				insertProduct(
					ctx, t, testDB, priceInQuantityOutID, probeKeyword+"-RANGE-QUANTITY-OUT", nil,
					1000, statusInStock, categoryElectronics, new(base),
				)
				insertProduct(
					ctx, t, testDB, priceOutQuantityInID, probeKeyword+"-RANGE-PRICE-OUT", nil,
					1001, statusInStock, categoryElectronics, new(base),
				)
				setQuantity(ctx, t, testDB, 9, lowID)
				setQuantity(ctx, t, testDB, 10, matchID, priceOutQuantityInID)
				setQuantity(ctx, t, testDB, 11, highID, priceInQuantityOutID)

				price := mustPriceFilter(t)
				quantity := int32(10)
				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:     new(probeKeyword + "-RANGE"),
					MinPrice:    &price,
					MaxPrice:    &price,
					MinQuantity: &quantity,
					MaxQuantity: &quantity,
					Limit:       10,
					Ascending:   false,
				})
				require.NoError(t, err)
				require.Len(t, page, 1)
				assert.Equal(t, mustParse(t, matchID), page[0].ID())
			})
		})

		t.Run("昇順で、日時が同じ商品を1件ずつ最後のページまで重複も漏れもなく返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				low, middle := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				high := newSearchProbe(probeIDs[2], probeKeyword+"-3")
				// 登録日時だけを ID と違う順にして、登録日時でページを送る誤りを見つけられるようにします。
				low.createdAt, high.createdAt = searchBase.Add(time.Hour), searchBase.Add(2*time.Hour)
				insertSearchProbes(ctx, t, testDB, middle, low, high)

				params := domainproduct.ListParams{
					Keyword:   new(probeKeyword),
					Limit:     1,
					Ascending: true,
				}
				assertSinglePages(
					t,
					[]string{probeIDs[0], probeIDs[1], probeIDs[2]},
					func(last *domainproduct.Product) (domainproduct.Products, error) {
						if last != nil {
							params.AfterPublishedAt, params.AfterID = last.PublishedAt(), new(last.ID())
						}
						return repo.FindPublishedList(ctx, params)
					},
				)
			})
		})

		t.Run("降順で、日時が同じ商品を1件ずつ最後のページまで重複も漏れもなく返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				low, middle := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				high := newSearchProbe(probeIDs[2], probeKeyword+"-3")
				// 登録日時だけを ID と違う順にして、登録日時でページを送る誤りを見つけられるようにします。
				low.createdAt, high.createdAt = searchBase.Add(time.Hour), searchBase.Add(2*time.Hour)
				insertSearchProbes(ctx, t, testDB, middle, low, high)

				params := domainproduct.ListParams{
					Keyword:   new(probeKeyword),
					Limit:     1,
					Ascending: false,
				}
				assertSinglePages(
					t,
					[]string{probeIDs[2], probeIDs[1], probeIDs[0]},
					func(last *domainproduct.Product) (domainproduct.Products, error) {
						if last != nil {
							params.AfterPublishedAt, params.AfterID = last.PublishedAt(), new(last.ID())
						}
						return repo.FindPublishedList(ctx, params)
					},
				)
			})
		})

		t.Run("limitが0の場合、0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertSearchProbes(ctx, t, testDB, newSearchProbe(probeIDs[0], probeKeyword))

				actual, err := repo.FindPublishedList(ctx, domainproduct.ListParams{Limit: 0})
				require.NoError(t, err)
				assert.NotNil(t, actual)
				assert.Empty(t, actual)
			})
		})

		t.Run("商品ごとに、自分の状態とカテゴリの名前と画像と、NULLになり得る項目を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first, second := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				second.statusID, second.categoryID = statusOutOfStock, categoryBooks
				second.description, second.threshold = new("説明"), new(int32(3))
				insertSearchProbes(ctx, t, testDB, first, second)
				insertProbeImages(ctx, t, testDB, first, second)

				actual, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword: new(probeKeyword), Limit: 10, Ascending: true,
				})
				require.NoError(t, err)
				require.Len(t, actual, 2)
				assertOwnMastersAndImage(ctx, t, testDB, first, actual[0])
				assertOwnMastersAndImage(ctx, t, testDB, second, actual[1])
				assert.Nil(t, actual[0].Description())
				assert.Nil(t, actual[0].StockWarningThreshold())
				assert.Equal(t, new("説明"), actual[1].Description())
				assert.Equal(t, new(3), actual[1].StockWarningThreshold())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindPublishedList(ctx, domainproduct.ListParams{Limit: -1, Ascending: false})
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("不正な行(価格が負数)が含まれるとデータ不整合としてErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				invalidID := "eeeeeeee-0000-4000-8000-0000000000e1"
				// price=-1 はドメイン不変条件違反(再構築エラー)を誘発する。
				insertProduct(ctx, t, testDB, invalidID, probeKeyword+"-BADPRICE", nil, -1, statusInStock, categoryElectronics, new(base))

				actual, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					Keyword:   new(probeKeyword),
					Limit:     10,
					Ascending: false,
				})
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
				require.NotErrorIs(t, err, money.ErrNegativePrice)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.FindPublishedList(ctx, domainproduct.ListParams{Limit: 1})
			assert.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_CountPublished(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数の結合を省けるように、商品は実在する状態とカテゴリを必ず持つ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				var required int
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "product.test_required_masters"), testDB).
					Raw(requiredMastersSQL).Scan(&required).Error)
				assert.Equal(t, 2, required)
			})
		})

		t.Run("公開済み商品のうち全検索条件に一致する件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 1, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBE721"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000001",
					keyword+"-match", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000002",
					keyword+"-price-out", nil, 2000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000003",
					keyword+"-unpublished", nil, 1000, statusInStock, categoryElectronics, nil,
				)

				price := mustPriceFilter(t)
				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					CategoryID: new(mustParse(t, categoryElectronics)),
					StatusID:   new(mustParse(t, statusInStock)), Keyword: &keyword,
					MinPrice: &price, MaxPrice: &price,
					MinQuantity: new(int32(10)), MaxQuantity: new(int32(10)),
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("category_idフィルタは該当カテゴリの件数のみを数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 2, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBECAT"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000a",
					keyword+"-electronics", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000b",
					keyword+"-books", nil, 1000, statusInStock, categoryBooks, &publishedAt,
				)

				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					CategoryID: new(mustParse(t, categoryElectronics)), Keyword: &keyword,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("category_codesフィルタは指定したカテゴリの件数を合算する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 2, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBECODES"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000001a",
					keyword+"-electronics", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000001b",
					keyword+"-books", nil, 1000, statusInStock, categoryBooks, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000001c",
					keyword+"-clothes", nil, 1000, statusInStock, categoryClothes, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000001d",
					keyword+"-unpublished", nil, 1000, statusInStock, categoryElectronics, nil,
				)

				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					CategoryCodes: []int16{categoryCodeElectronics, categoryCodeBooks}, Keyword: &keyword,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(2), count)
			})
		})

		t.Run("status_codesフィルタは指定したステータスの件数を合算する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 2, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBESTATUS"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000002a",
					keyword+"-in", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000002b",
					keyword+"-out", nil, 1000, statusOutOfStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000002c",
					keyword+"-unpublished", nil, 1000, statusOutOfStock, categoryElectronics, nil,
				)

				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					StatusCodes: []int16{statusCodeOutOfStock}, Keyword: &keyword,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("status_idフィルタは該当ステータスの件数のみを数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 3, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBESTATUS"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000c",
					keyword+"-in-stock", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000d",
					keyword+"-out-of-stock", nil, 1000, statusOutOfStock, categoryElectronics, &publishedAt,
				)

				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					StatusID: new(mustParse(t, statusInStock)), Keyword: &keyword,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("keywordは名称と説明の両方に部分一致する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 4, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBEKEYWORD"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000e",
					keyword+"-in-name", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-00000000000f",
					"unrelated-name", new("説明に"+keyword+"を含む"),
					1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000010",
					"unrelated-other", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)

				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{Keyword: &keyword})
				require.NoError(t, err)
				assert.Equal(t, int64(2), count)
			})
		})

		t.Run("価格と在庫数は境界値を含む範囲で絞り込まれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 5, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBERANGE"
				lowID := "dddddddd-0000-4000-8000-000000000011"
				matchID := "dddddddd-0000-4000-8000-000000000012"
				highID := "dddddddd-0000-4000-8000-000000000013"
				quantityLowID := "dddddddd-0000-4000-8000-000000000018"
				quantityOutID := "dddddddd-0000-4000-8000-000000000014"
				insertProduct(
					ctx, t, testDB, lowID, keyword+"-low", nil, 999, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, matchID, keyword+"-match", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, highID, keyword+"-high", nil, 1001, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, quantityOutID,
					keyword+"-quantity-high", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, quantityLowID,
					keyword+"-quantity-low", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				setQuantity(ctx, t, testDB, 11, quantityOutID)
				setQuantity(ctx, t, testDB, 9, quantityLowID)

				price := mustPriceFilter(t)
				quantity := int32(10)
				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					Keyword: &keyword, MinPrice: &price, MaxPrice: &price,
					MinQuantity: &quantity, MaxQuantity: &quantity,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("一致する公開商品が無い場合は0を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					Keyword: new("COUNTPROBENOMATCH"),
				})
				require.NoError(t, err)
				assert.Equal(t, int64(0), count)
			})
		})

		t.Run("同一条件では一覧の件数と一致する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				publishedAt := time.Date(2099, time.February, 6, 0, 0, 0, 0, time.UTC)
				keyword := "COUNTPROBEPARITY"
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000015",
					keyword+"-match", nil, 1000, statusInStock, categoryElectronics, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000016",
					keyword+"-other-category", nil, 1000, statusInStock, categoryBooks, &publishedAt,
				)
				insertProduct(
					ctx, t, testDB, "dddddddd-0000-4000-8000-000000000017",
					keyword+"-unpublished", nil, 1000, statusInStock, categoryElectronics, nil,
				)

				categoryID := new(mustParse(t, categoryElectronics))
				page, err := repo.FindPublishedList(ctx, domainproduct.ListParams{
					CategoryID: categoryID, Keyword: &keyword,
					Limit:     100,
					Ascending: false,
				})
				require.NoError(t, err)
				count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{
					CategoryID: categoryID, Keyword: &keyword,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(len(page)), count)
			})
		})

		t.Run("コードの条件が無ければ、状態とカテゴリの表を読まずに数える", func(t *testing.T) {
			t.Parallel()

			assertCountMasterReads(t, testDB, repo.CountPublished)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{})
			assert.Zero(t, count)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("コードの条件があっても、キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			count, err := repo.CountPublished(ctx, domainproduct.SearchFilter{CategoryCodes: []int16{categoryCodeElectronics}})
			assert.Zero(t, count)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindPublishedByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	publishedID := "ffffffff-0000-4000-8000-000000000001"
	unpublishedID := "ffffffff-0000-4000-8000-000000000002"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開中の商品をIDで取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, publishedID, probeKeyword+"-PUB", new("説明"), 1999, statusInStock, categoryElectronics, new(base))
				insertProductImagesForRead(ctx, t, testDB, mustParse(t, publishedID))

				got, err := repo.FindPublishedByID(ctx, mustParse(t, publishedID))
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, mustParse(t, publishedID), got.ID())
				require.NotNil(t, got.Description())
				assert.Equal(t, "説明", *got.Description())
				assert.Equal(t, "1999", got.Price().String())
				assert.Equal(t, 10, got.Quantity())
				assert.Nil(t, got.StockWarningThreshold())
				// 固定参照マスタとの結合で解決した status / category を ID・名称とも実 DB 経由で固定する
				// （SQL の結合エイリアス取り違え＝status/category の名称入れ替わりを検出するため、異なる 2 値で検証）。
				assert.Equal(t, mustParse(t, statusInStock), got.Status().ID())
				assert.Equal(t, "在庫あり", got.Status().Name())
				assert.Equal(t, mustParse(t, categoryElectronics), got.Category().ID())
				assert.Equal(t, "電子機器", got.Category().Name())
				// DB は timestamptz をローカルタイムゾーンで返すため、格納した瞬間の一致で比較する。
				require.NotNil(t, got.PublishedAt())
				assert.True(t, base.Equal(*got.PublishedAt()))
				images := got.Images()
				require.Len(t, images, 2)
				assert.Equal(t, "products/read-first.png", images[0].ImagePath())
				assert.Equal(t, "products/read-last.png", images[1].ImagePath())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB のエラーは、NotFound ではなく、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			got, err := newIsolatedRepository(t).FindPublishedByID(t.Context(), uuidtestkit.NewTestFromSalt(t, "undefined_table"))
			assert.Nil(t, got)
			requireUndefinedTable(t, err)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("商品が見つかっても画像の取得に失敗すれば内部エラーを返す", func(t *testing.T) {
			t.Parallel()

			var statuses []string
			schema := testkit.NewIsolatedSchema(t, "products", "product_statuses", "product_categories")
			db := schema.Open(t, logging.NewTestLogger(t), func(record testkit.StatementRecord) {
				statuses = append(statuses, record.Status)
			})
			isolated := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: db}
			ctx := t.Context()
			q := query.Use(driver.Gorm(ctx, db))
			require.NoError(t, q.ProductStatus.WithContext(driver.WithQueryName(ctx, "product.test_insert_status")).
				Create(&model.ProductStatus{
					ID: mustParse(t, statusInStock), Name: "在庫あり", Code: 1, SortKey: 1, CreatedAt: base, UpdatedAt: base,
				}))
			require.NoError(t, q.ProductCategory.WithContext(driver.WithQueryName(ctx, "product.test_insert_category")).
				Create(&model.ProductCategory{
					ID: mustParse(t, categoryElectronics), Name: "電子機器", Code: 1, SortKey: 1, CreatedAt: base, UpdatedAt: base,
				}))
			insertProduct(ctx, t, db, publishedID, probeKeyword+"-PUB", nil, 1999, statusInStock, categoryElectronics, &base)

			statuses = nil
			got, err := isolated.FindPublishedByID(ctx, mustParse(t, publishedID))
			assert.Nil(t, got)
			requireUndefinedTable(t, err)
			assert.Equal(t, []string{"success", "error"}, statuses)
		})

		t.Run("キャンセル済みコンテキストでは、NotFoundではなくErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindPublishedByID(ctx, uuidtestkit.NewTestFromSalt(t, "canceled"))
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("未存在のIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindPublishedByID(ctx, uuidtestkit.NewTestFromSalt(t, "find_published_by_id_missing"))
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("非公開(published_atがNULL)の商品はNotFoundを返し存在を秘匿する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// published_at が NULL の行は公開述語に合致しないため、未存在と同じ NotFound が返る（存在秘匿）。
				insertProduct(ctx, t, testDB, unpublishedID, probeKeyword+"-UNPUB", nil, 1999, statusInStock, categoryElectronics, nil)

				got, err := repo.FindPublishedByID(ctx, mustParse(t, unpublishedID))
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("不正な行(価格が負数)が取得されるとデータ不整合としてErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				invalidID := "ffffffff-0000-4000-8000-000000000003"
				// price=-1 はドメイン不変条件違反(再構築エラー)を誘発する。公開述語を通すため published_at は設定する。
				insertProduct(ctx, t, testDB, invalidID, probeKeyword+"-BADPRICE", nil, -1, statusInStock, categoryElectronics, new(base))

				got, err := repo.FindPublishedByID(ctx, mustParse(t, invalidID))
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)
				require.NotErrorIs(t, err, money.ErrNegativePrice)
			})
		})
	})
}

func Test_rowToProduct(t *testing.T) {
	t.Parallel()

	publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	id := uuidtestkit.NewTestFromSalt(t, "row_to_product_id")
	statusID := uuidtestkit.NewTestFromSalt(t, "row_to_product_status")
	categoryID := uuidtestkit.NewTestFromSalt(t, "row_to_product_category")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品行(マスタ JOIN 込み)をドメインエンティティへ変換する", func(t *testing.T) {
			t.Parallel()
			row := model.Product{
				ID:                    id,
				Name:                  "商品",
				Description:           new("説明"),
				Price:                 decimal.FromInt(1999),
				Quantity:              100,
				StockWarningThreshold: new(int32(10)),
				StatusID:              statusID,
				CategoryID:            categoryID,
				PublishedAt:           new(publishedAt),
				LockVersion:           3,
				CreatedAt:             testCreatedAt,
			}
			imageID := uuidtestkit.NewTestFromSalt(t, "row_image")
			row.Images = []*model.ProductImage{{ID: imageID, ProductID: id, ImagePath: "products/earphone.png", DisplaySort: 1}}
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			row.Category = &model.ProductCategory{Name: "電子機器"}
			got, err := rowToProduct(&row)
			require.NoError(t, err)
			assert.Equal(t, id, got.ID())
			assert.Equal(t, "商品", got.Name())
			assert.Equal(t, "1999", got.Price().String())
			assert.Equal(t, 100, got.Quantity())
			require.NotNil(t, got.StockWarningThreshold())
			assert.Equal(t, 10, *got.StockWarningThreshold())
			assert.Equal(t, statusID, got.Status().ID())
			assert.Equal(t, "在庫あり", got.Status().Name())
			assert.Equal(t, categoryID, got.Category().ID())
			assert.Equal(t, "電子機器", got.Category().Name())
			require.NotNil(t, got.PublishedAt())
			assert.Equal(t, publishedAt, *got.PublishedAt())
			require.NotNil(t, got.Description())
			assert.Equal(t, "説明", *got.Description())
			images := got.Images()
			require.Len(t, images, 1)
			assert.Equal(t, imageID, images[0].ID())
			assert.Equal(t, "products/earphone.png", images[0].ImagePath())
			assert.Equal(t, 1, images[0].DisplaySort())
			assert.Equal(t, 3, got.Version())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カテゴリだけが欠けていればErrInternalを返す", func(t *testing.T) {
			t.Parallel()
			row := productsRow(t, id)
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			_, err := rowToProduct(&row)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("状態だけが欠けていればErrInternalを返す", func(t *testing.T) {
			t.Parallel()
			row := productsRow(t, id)
			row.Category = &model.ProductCategory{Name: "電子機器"}
			_, err := rowToProduct(&row)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("不変条件違反(価格が負数)はデータ不整合としてErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()
			row := model.Product{
				ID:          id,
				Name:        "商品",
				Price:       decimal.FromInt(-1),
				Quantity:    100,
				StatusID:    statusID,
				CategoryID:  categoryID,
				PublishedAt: new(publishedAt),
				CreatedAt:   testCreatedAt,
			}
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			row.Category = &model.ProductCategory{Name: "電子機器"}
			got, err := rowToProduct(&row)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("JOIN で解決したステータス名が空の場合はデータ不整合としてErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()
			row := model.Product{
				ID:          id,
				Name:        "商品",
				Price:       decimal.FromInt(1999),
				Quantity:    100,
				StatusID:    statusID,
				CategoryID:  categoryID,
				PublishedAt: new(publishedAt),
				CreatedAt:   testCreatedAt,
			}
			row.Status = &model.ProductStatus{Name: ""}
			row.Category = &model.ProductCategory{Name: "電子機器"}
			got, err := rowToProduct(&row)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("JOIN で解決したカテゴリ名が空の場合はデータ不整合としてErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()
			row := model.Product{
				ID:          id,
				Name:        "商品",
				Price:       decimal.FromInt(1999),
				Quantity:    100,
				StatusID:    statusID,
				CategoryID:  categoryID,
				PublishedAt: new(publishedAt),
				CreatedAt:   testCreatedAt,
			}
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			row.Category = &model.ProductCategory{Name: ""}
			got, err := rowToProduct(&row)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("バージョンが下限未満の行はエンティティ再構築の失敗としてErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()
			row := model.Product{
				ID:          id,
				Name:        "商品",
				Price:       decimal.FromInt(1999),
				Quantity:    100,
				StatusID:    statusID,
				CategoryID:  categoryID,
				PublishedAt: new(publishedAt),
				LockVersion: 0,
				CreatedAt:   testCreatedAt,
			}
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			row.Category = &model.ProductCategory{Name: "電子機器"}
			got, err := rowToProduct(&row)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
			require.NotErrorIs(t, err, domainproduct.ErrInvalidVersion)
		})
	})
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品を登録し image_path / published_at / 説明を往復して取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "create_roundtrip_id")
				publishedAt := time.Date(2099, time.June, 1, 0, 0, 0, 0, time.UTC)
				statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
				require.NoError(t, err)
				categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
				require.NoError(t, err)
				price, err := money.NewPrice(decimal.FromInt(1999))
				require.NoError(t, err)
				entity, err := domainproduct.New(id, domainproduct.Attributes{
					Name:                  "作成商品",
					Description:           new("<p>リッチテキスト説明</p>"),
					Price:                 price,
					Quantity:              100,
					StockWarningThreshold: new(10),
					Status:                statusRef,
					Category:              categoryRef,
					PublishedAt:           new(publishedAt),
					Images: []domainproduct.Image{
						domainproduct.NewImage(
							uuidtestkit.NewTestFromSalt(t, "create_image_1"),
							domainproduct.ImageAttributes{ImagePath: "products/created.png", DisplaySort: 1},
						),
						domainproduct.NewImage(
							uuidtestkit.NewTestFromSalt(t, "create_image_2"),
							domainproduct.ImageAttributes{ImagePath: "products/created-sub.png", DisplaySort: 2},
						),
					},
				}, testCreatedAt)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, entity))

				got, err := repo.FindPublishedByID(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, "作成商品", got.Name())
				require.NotNil(t, got.Description())
				assert.Equal(t, "<p>リッチテキスト説明</p>", *got.Description())
				require.Len(t, got.Images(), 2)
				assert.Equal(t, "products/created.png", got.Images()[0].ImagePath())
				assert.Equal(t, 1, got.Images()[0].DisplaySort())
				assert.Equal(t, "products/created-sub.png", got.Images()[1].ImagePath())
				assert.Equal(t, 2, got.Images()[1].DisplaySort())
				require.NotNil(t, got.PublishedAt())
				assert.True(t, publishedAt.Equal(*got.PublishedAt()))
			})
		})

		t.Run("渡した値を商品と画像の対応する列へ書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const (
					id       = "bbbbbbbb-0000-4000-8000-000000000011"
					firstID  = "bbbbbbbb-0000-4000-8000-000000000012"
					secondID = "bbbbbbbb-0000-4000-8000-000000000013"
				)
				attrs := distinctAttributes(t)
				attrs.Images = []domainproduct.Image{
					domainproduct.NewImage(mustParse(t, firstID), domainproduct.ImageAttributes{ImagePath: "products/first.png", DisplaySort: 3}),
					domainproduct.NewImage(mustParse(t, secondID), domainproduct.ImageAttributes{ImagePath: "products/second.png", DisplaySort: 7}),
				}
				entity, err := domainproduct.New(mustParse(t, id), attrs, testCreatedAt)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, entity))

				assertDistinctRow(ctx, t, testDB, mustParse(t, id), 1)
				imageColumns, err := testkit.ColumnNames(ctx, testDB, model.TableNameProductImage)
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{
					"id", "product_id", "image_path", "display_sort", "deleted_at", "created_at", "updated_at",
				}, imageColumns)
				now := requireTransactionTime(ctx, t, testDB)
				assert.Equal(t, map[uuid.UUID]model.ProductImage{
					mustParse(t, firstID): {
						ID: mustParse(t, firstID), ProductID: mustParse(t, id), ImagePath: "products/first.png", DisplaySort: 3,
						CreatedAt: now, UpdatedAt: now,
					},
					mustParse(t, secondID): {
						ID: mustParse(t, secondID), ProductID: mustParse(t, id), ImagePath: "products/second.png", DisplaySort: 7,
						CreatedAt: now, UpdatedAt: now,
					},
				}, findImageRows(ctx, t, testDB, mustParse(t, id)))
			})
		})

		t.Run("在庫数と警告のしきい値が0なら、0のまま書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "create_zero_id")
				attrs := distinctAttributes(t)
				attrs.Quantity, attrs.StockWarningThreshold = 0, new(0)
				entity, err := domainproduct.New(id, attrs, testCreatedAt)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, entity))

				assertZeroStock(ctx, t, testDB, id)
			})
		})

		t.Run("廃番の商品は廃番日時を書き、公開日時はNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "create_discontinued_id")
				attrs := distinctAttributes(t)
				attrs.PublishedAt = nil
				discontinuedAt := time.Date(2099, time.July, 2, 3, 4, 5, 0, time.UTC)
				attrs.DiscontinuedAt = &discontinuedAt
				entity, err := domainproduct.New(id, attrs, testCreatedAt)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, entity))

				assertPublication(ctx, t, testDB, id, nil, &discontinuedAt)
			})
		})

		t.Run("版と更新日時は DB の既定値になり、登録日時は渡した値になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "create_defaults_id")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, nil)))

				row := takeProductRow(ctx, t, testDB, id)
				assert.Equal(t, int32(1), row.LockVersion)
				assert.Equal(t, testCreatedAt, row.CreatedAt)
				assert.Equal(t, requireTransactionTime(ctx, t, testDB), row.UpdatedAt)
			})
		})

		t.Run("published_at が nil・画像が空の場合、DB へ NULL と 0 件として登録される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "create_nil_optional_id")
				statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
				require.NoError(t, err)
				categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
				require.NoError(t, err)
				price, err := money.NewPrice(decimal.FromInt(500))
				require.NoError(t, err)
				entity, err := domainproduct.New(id, domainproduct.Attributes{
					Name:     "未公開商品",
					Price:    price,
					Quantity: 0,
					Status:   statusRef,
					Category: categoryRef,
				}, testCreatedAt)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, entity))

				// 公開述語(published_at IS NOT NULL)で除外されるため FindPublishedByID では読み戻せない。
				assert.Nil(t, takeProductRow(ctx, t, testDB, id).PublishedAt)
				assert.Empty(t, findImageRows(ctx, t, testDB, id))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			id := uuidtestkit.NewTestFromSalt(t, "create_canceled_id")
			statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
			require.NoError(t, err)
			categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
			require.NoError(t, err)
			price, err := money.NewPrice(decimal.FromInt(100))
			require.NoError(t, err)
			entity, err := domainproduct.New(id, domainproduct.Attributes{
				Name:     "キャンセル商品",
				Price:    price,
				Quantity: 1,
				Status:   statusRef,
				Category: categoryRef,
			}, testCreatedAt)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err = repo.Create(ctx, entity)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	unpublishedID := "aaaaaaaa-0000-4000-8000-000000000001"
	versionedID := "aaaaaaaa-0000-4000-8000-000000000002"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非公開(published_atがNULL)の商品も取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, unpublishedID, probeKeyword+"-UNPUB-ANY", nil, 1999, statusInStock, categoryElectronics, nil)

				got, err := repo.FindByID(ctx, mustParse(t, unpublishedID))
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, mustParse(t, unpublishedID), got.ID())
				assert.Equal(t, probeKeyword+"-UNPUB-ANY", got.Name())
				assert.Nil(t, got.PublishedAt())
			})
		})

		t.Run("DBに永続化されたversionがエンティティに反映される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, versionedID, probeKeyword+"-VER", nil, 1999, statusInStock, categoryElectronics, new(base))
				// 初期値(1)との区別が付くよう、DB 側のバージョンだけを進めた行を用意する。
				setVersion(ctx, t, testDB, 3, mustParse(t, versionedID))

				got, err := repo.FindByID(ctx, mustParse(t, versionedID))
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, 3, got.Version())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB のエラーは、NotFound ではなく、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			got, err := newIsolatedRepository(t).FindByID(t.Context(), uuidtestkit.NewTestFromSalt(t, "undefined_table"))
			assert.Nil(t, got)
			requireUndefinedTable(t, err)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("キャンセル済みコンテキストでは、NotFoundではなくErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindByID(ctx, uuidtestkit.NewTestFromSalt(t, "canceled"))
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("未存在のIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindByID(ctx, uuidtestkit.NewTestFromSalt(t, "find_by_id_missing"))
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}

func Test_repository_Update(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	updatedID := "bbbbbbbb-0000-4000-8000-000000000001"
	conflictID := "bbbbbbbb-0000-4000-8000-000000000002"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新に成功すると採番後のversionを返しDBの行が更新される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
					ID: mustParse(t, updatedID), Name: probeKeyword + "-UPD", Price: decimal.FromInt(1999), Quantity: 10,
					StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), PublishedAt: &base,
					CreatedAt: testCreatedAt, UpdatedAt: testCreatedAt.Add(time.Hour),
				})

				entity, err := repo.FindByID(ctx, mustParse(t, updatedID))
				require.NoError(t, err)
				require.Equal(t, 1, entity.Version())

				statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusOutOfStock), "在庫切れ")
				require.NoError(t, err)
				categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryBooks), "書籍")
				require.NoError(t, err)
				price, err := money.NewPrice(decimal.FromInt(2500))
				require.NoError(t, err)
				publishedAt := base.Add(24 * time.Hour)
				require.NoError(t, entity.Update(domainproduct.Attributes{
					Name:                  "更新後商品",
					Description:           new("更新後の説明"),
					Price:                 price,
					Quantity:              5,
					StockWarningThreshold: new(3),
					Status:                statusRef,
					Category:              categoryRef,
					PublishedAt:           new(publishedAt),
				}))

				version, err := repo.Update(ctx, entity)
				require.NoError(t, err)
				assert.Equal(t, 2, version)

				got, err := repo.FindByID(ctx, mustParse(t, updatedID))
				require.NoError(t, err)
				assert.Equal(t, "更新後商品", got.Name())
				require.NotNil(t, got.Description())
				assert.Equal(t, "更新後の説明", *got.Description())
				assert.Equal(t, "2500", got.Price().String())
				assert.Equal(t, 5, got.Quantity())
				require.NotNil(t, got.StockWarningThreshold())
				assert.Equal(t, 3, *got.StockWarningThreshold())
				assert.Equal(t, mustParse(t, statusOutOfStock), got.Status().ID())
				assert.Equal(t, mustParse(t, categoryBooks), got.Category().ID())
				require.NotNil(t, got.PublishedAt())
				assert.True(t, publishedAt.Equal(*got.PublishedAt()))
				assert.Equal(t, 2, got.Version())
				assert.True(t, testCreatedAt.Equal(got.CreatedAt()))
				assert.Equal(t, requireTransactionTime(ctx, t, testDB), takeProductRow(ctx, t, testDB, mustParse(t, updatedID)).UpdatedAt)
			})
		})

		t.Run("description / stock_warning_threshold / published_at を nil で更新するとDBへNULLとして書き込まれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_clear_nullable_id")
				statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
				require.NoError(t, err)
				categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
				require.NoError(t, err)
				price, err := money.NewPrice(decimal.FromInt(1999))
				require.NoError(t, err)
				entity, err := domainproduct.New(id, domainproduct.Attributes{
					Name:                  "クリア対象商品",
					Description:           new("<p>クリア前の説明</p>"),
					Price:                 price,
					Quantity:              5,
					StockWarningThreshold: new(10),
					Status:                statusRef,
					Category:              categoryRef,
					PublishedAt:           new(base),
				}, testCreatedAt)
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, entity))

				loaded, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				// クリア前が非 NULL であることを確かめないと、最初から NULL だった場合と区別が付かない。
				require.NotNil(t, loaded.Description())
				require.NotNil(t, loaded.StockWarningThreshold())
				require.NotNil(t, loaded.PublishedAt())

				require.NoError(t, loaded.Update(domainproduct.Attributes{
					Name:     loaded.Name(),
					Price:    loaded.Price(),
					Quantity: loaded.Quantity(),
					Status:   loaded.Status(),
					Category: loaded.Category(),
				}))

				version, err := repo.Update(ctx, loaded)
				require.NoError(t, err)
				assert.Equal(t, 2, version)

				// FindByID は公開述語を持たないため、published_at をクリアした後も読み戻せる。
				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				assert.Nil(t, got.Description())
				assert.Nil(t, got.StockWarningThreshold())
				assert.Nil(t, got.PublishedAt())
			})
		})

		t.Run("渡した値を対応する列へ書き、登録日時とほかの商品は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const (
					id      = "bbbbbbbb-0000-4000-8000-000000000021"
					otherID = "bbbbbbbb-0000-4000-8000-000000000022"
				)
				for _, productID := range []string{id, otherID} {
					productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
						ID: mustParse(t, productID), Name: probeKeyword + "-COLUMNS", Price: decimal.FromInt(1999), Quantity: 10,
						StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
						CreatedAt: testCreatedAt, UpdatedAt: testCreatedAt,
					})
				}
				setVersion(ctx, t, testDB, 4, mustParse(t, id), mustParse(t, otherID))
				otherBefore := takeProductRow(ctx, t, testDB, mustParse(t, otherID))
				// 上書きを見つけられるよう、行と違う登録日時を渡す。
				entity, err := domainproduct.Reconstruct(mustParse(t, id), distinctAttributes(t), 4, testCreatedAt.Add(time.Hour))
				require.NoError(t, err)

				version, err := repo.Update(ctx, entity)

				require.NoError(t, err)
				assert.Equal(t, 5, version)
				assertDistinctRow(ctx, t, testDB, mustParse(t, id), 5)
				assert.Equal(t, otherBefore, takeProductRow(ctx, t, testDB, mustParse(t, otherID)))
			})
		})

		t.Run("在庫数と警告のしきい値を0にすると、0を書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_zero_id")
				productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
					ID: id, Name: probeKeyword + "-ZERO", Price: decimal.FromInt(1999), Quantity: 8, StockWarningThreshold: new(int32(5)),
					StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
				})
				attrs := distinctAttributes(t)
				attrs.Quantity, attrs.StockWarningThreshold = 0, new(0)
				entity, err := domainproduct.Reconstruct(id, attrs, 1, testCreatedAt)
				require.NoError(t, err)

				_, err = repo.Update(ctx, entity)

				require.NoError(t, err)
				assertZeroStock(ctx, t, testDB, id)
			})
		})

		t.Run("廃番にすると廃番日時を書き、公開日時をNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_discontinued_id")
				insertProduct(ctx, t, testDB, id.String(), probeKeyword+"-DISC", nil, 1999, statusInStock, categoryElectronics, new(base))
				attrs := distinctAttributes(t)
				attrs.PublishedAt = nil
				discontinuedAt := time.Date(2099, time.July, 2, 3, 4, 5, 0, time.UTC)
				attrs.DiscontinuedAt = &discontinuedAt
				entity, err := domainproduct.Reconstruct(id, attrs, 1, testCreatedAt)
				require.NoError(t, err)

				_, err = repo.Update(ctx, entity)

				require.NoError(t, err)
				assertPublication(ctx, t, testDB, id, nil, &discontinuedAt)
			})
		})

		t.Run("廃番日時の無い商品で更新すると廃番日時をNULLにし、公開日時を書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_clear_discontinued_id")
				productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
					ID: id, Name: probeKeyword + "-UNDISC", Price: decimal.FromInt(1999), Quantity: 10,
					StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), DiscontinuedAt: &base,
				})
				attrs := distinctAttributes(t)
				publishedAt := time.Date(2099, time.July, 2, 3, 4, 5, 0, time.UTC)
				attrs.PublishedAt = &publishedAt
				attrs.DiscontinuedAt = nil
				entity, err := domainproduct.Reconstruct(id, attrs, 1, testCreatedAt)
				require.NoError(t, err)

				_, err = repo.Update(ctx, entity)

				require.NoError(t, err)
				assertPublication(ctx, t, testDB, id, &publishedAt, nil)
			})
		})

		t.Run("画像もエンティティが保持する集合へ一致する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_images_id")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "update_images_before", "products/before.png", 1),
				})))

				loaded, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.NoError(t, loaded.Update(domainproduct.Attributes{
					Name:     loaded.Name(),
					Price:    loaded.Price(),
					Quantity: loaded.Quantity(),
					Status:   loaded.Status(),
					Category: loaded.Category(),
					Images: []domainproduct.Image{
						newImage(t, "update_images_after", "products/after.png", 1),
					},
				}))

				version, err := repo.Update(ctx, loaded)
				require.NoError(t, err)
				assert.Equal(t, 2, version)

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 1)
				assert.Equal(t, "products/after.png", got.Images()[0].ImagePath())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("バージョンが一致しない場合は画像に触れない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_images_conflict_id")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "update_images_conflict", "products/kept.png", 1),
				})))

				stale, err := repo.FindByID(ctx, id)
				require.NoError(t, err)

				setVersion(ctx, t, testDB, 2, id)

				require.NoError(t, stale.Update(domainproduct.Attributes{
					Name:     stale.Name(),
					Price:    stale.Price(),
					Quantity: stale.Quantity(),
					Status:   stale.Status(),
					Category: stale.Category(),
					Images: []domainproduct.Image{
						newImage(t, "update_images_conflict_new", "products/rejected.png", 1),
					},
				}))

				_, err = repo.Update(ctx, stale)
				require.ErrorIs(t, err, domainproduct.ErrVersionConflict)

				live, deleted := countProductImages(ctx, t, testDB, id)
				assert.Equal(t, 1, live)
				assert.Equal(t, 0, deleted)

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 1)
				assert.Equal(t, "products/kept.png", got.Images()[0].ImagePath())
			})
		})

		t.Run("存在しない商品の更新はErrVersionConflictを返し、商品も画像も作らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				entity := newProductWithImages(t, uuidtestkit.NewTestFromSalt(t, "update_missing_id"), []domainproduct.Image{
					newImage(t, "update_missing_image", "products/missing.png", 1),
				})

				version, err := repo.Update(ctx, entity)

				require.ErrorIs(t, err, domainproduct.ErrVersionConflict)
				assert.Equal(t, 0, version)
				q := query.Use(driver.Gorm(ctx, testDB))
				products, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_count_created")).
					Where(q.Product.ID.Eq(entity.ID())).Count()
				require.NoError(t, err)
				assert.Zero(t, products)
				assert.Empty(t, findImageRows(ctx, t, testDB, entity.ID()))
			})
		})

		t.Run("画像の表示順が衝突するとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "update_steal_display_sort_id")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "update_steal_kept", "products/kept.png", 1),
				})))
				attrs := distinctAttributes(t)
				attrs.Images = []domainproduct.Image{
					newImage(t, "update_steal_kept", "products/kept.png", 2),
					newImage(t, "update_steal_new", "products/new.png", 1),
				}
				entity, err := domainproduct.Reconstruct(id, attrs, 1, testCreatedAt)
				require.NoError(t, err)

				version, err := repo.Update(ctx, entity)

				require.ErrorIs(t, err, apperror.ErrConflict)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "product_images_product_id_display_sort_unique", pgErr.ConstraintName)
				require.NotErrorIs(t, err, domainproduct.ErrVersionConflict)
				assert.Equal(t, 0, version)
			})
		})

		t.Run("古いversionを持つエンティティの更新はErrVersionConflictを返しDBの行を変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, conflictID, probeKeyword+"-CONFLICT", nil, 1999, statusInStock, categoryElectronics, new(base))

				stale, err := repo.FindByID(ctx, mustParse(t, conflictID))
				require.NoError(t, err)

				// 読み込み後に他トランザクションが更新し、DB 側のバージョンだけが進んだ状態を再現する。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err = q.Product.WithContext(driver.WithQueryName(ctx, "product.test_update_by_other")).
					Where(q.Product.ID.Eq(mustParse(t, conflictID))).
					UpdateSimple(q.Product.Name.Value(probeKeyword+"-BY-OTHER"), q.Product.LockVersion.Add(1))
				require.NoError(t, err)

				require.NoError(t, stale.Update(domainproduct.Attributes{
					Name:                  "衝突する更新",
					Description:           stale.Description(),
					Price:                 stale.Price(),
					Quantity:              stale.Quantity(),
					StockWarningThreshold: stale.StockWarningThreshold(),
					Status:                stale.Status(),
					Category:              stale.Category(),
					PublishedAt:           stale.PublishedAt(),
					Images:                stale.Images(),
				}))

				version, err := repo.Update(ctx, stale)
				require.ErrorIs(t, err, domainproduct.ErrVersionConflict)
				require.NotErrorIs(t, err, apperror.ErrNotFound)
				assert.Equal(t, 0, version)

				got, err := repo.FindByID(ctx, mustParse(t, conflictID))
				require.NoError(t, err)
				assert.Equal(t, probeKeyword+"-BY-OTHER", got.Name())
				assert.Equal(t, 2, got.Version())
			})
		})

		t.Run("ID の行が無ければ ErrVersionConflict を返し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			isolated := newIsolatedRepository(t, "products", "product_images")
			insertProduct(
				ctx, t, isolated.db, conflictID, probeKeyword+"-OTHER", nil, 1999, statusInStock, categoryElectronics, new(base),
			)
			before := findAllProductRows(ctx, t, isolated.db)

			version, err := isolated.Update(ctx, reconstructWithVersion(t, "update_missing_id", 1))
			require.ErrorIs(t, err, domainproduct.ErrVersionConflict)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
			assert.Equal(t, 0, version)
			assert.Equal(t, before, findAllProductRows(ctx, t, isolated.db))
		})

		t.Run("DB のエラーは、競合ではなく、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			version, err := newIsolatedRepository(t).Update(t.Context(), reconstructWithVersion(t, "update_undefined_table", 1))
			assert.Equal(t, 0, version)
			requireUndefinedTable(t, err)
			require.NotErrorIs(t, err, domainproduct.ErrVersionConflict)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化され衝突とは区別される", func(t *testing.T) {
			t.Parallel()

			id := uuidtestkit.NewTestFromSalt(t, "update_canceled_id")
			statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
			require.NoError(t, err)
			categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
			require.NoError(t, err)
			price, err := money.NewPrice(decimal.FromInt(100))
			require.NoError(t, err)
			entity, err := domainproduct.New(id, domainproduct.Attributes{
				Name:     "キャンセル商品",
				Price:    price,
				Quantity: 1,
				Status:   statusRef,
				Category: categoryRef,
			}, testCreatedAt)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			version, err := repo.Update(ctx, entity)
			assert.Equal(t, 0, version)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, domainproduct.ErrVersionConflict)
		})

		t.Run("versionがINTEGER列に収まらない場合、クエリを発行せずオーバーフローエラーを返す", func(t *testing.T) {
			t.Parallel()

			entity := reconstructWithVersion(t, "update_version_overflow_id", math.MaxInt32+1)

			version, err := repo.Update(context.Background(), entity)
			assert.Equal(t, 0, version)
			require.ErrorIs(t, err, safecast.ErrOverflow)
		})
	})
}

// reconstructWithVersion は、指定バージョンで再構築した最小構成の商品エンティティを返します。
func reconstructWithVersion(t *testing.T, salt string, version int) *domainproduct.Product {
	t.Helper()

	statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
	require.NoError(t, err)
	categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
	require.NoError(t, err)
	price, err := money.NewPrice(decimal.FromInt(100))
	require.NoError(t, err)

	entity, err := domainproduct.Reconstruct(uuidtestkit.NewTestFromSalt(t, salt), domainproduct.Attributes{
		Name:     "再構築した商品",
		Price:    price,
		Quantity: 1,
		Status:   statusRef,
		Category: categoryRef,
	}, version, testCreatedAt)
	require.NoError(t, err)
	return entity
}

func Test_repository_LockByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	unpublishedID := "cccccccc-0000-4000-8000-000000000001"
	versionedID := "cccccccc-0000-4000-8000-000000000002"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非公開(published_atがNULL)の商品も取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, unpublishedID, probeKeyword+"-LOCK-UNPUB", nil, 1999, statusInStock, categoryElectronics, nil)

				got, err := repo.LockByID(ctx, mustParse(t, unpublishedID))
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, mustParse(t, unpublishedID), got.ID())
				assert.Equal(t, probeKeyword+"-LOCK-UNPUB", got.Name())
				assert.Nil(t, got.PublishedAt())
				assert.Equal(t, "在庫あり", got.Status().Name())
				assert.Equal(t, "電子機器", got.Category().Name())
			})
		})

		t.Run("商品の行だけをロックし、状態とカテゴリの行はロックしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := seededProductID(ctx, t, testDB)

				_, err := repo.LockByID(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, []string{"products"}, rowLockedTables(ctx, t, testDB))
			})
		})

		t.Run("DBに永続化されたversionがエンティティに反映される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, versionedID, probeKeyword+"-LOCK-VER", nil, 1999, statusInStock, categoryElectronics, new(base))
				// 初期値(1)との区別が付くよう、DB 側のバージョンだけを進めた行を用意する。
				setVersion(ctx, t, testDB, 4, mustParse(t, versionedID))

				got, err := repo.LockByID(ctx, mustParse(t, versionedID))
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, 4, got.Version())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストでは、NotFoundではなくErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.LockByID(ctx, uuidtestkit.NewTestFromSalt(t, "canceled"))
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("未存在のIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.LockByID(ctx, uuidtestkit.NewTestFromSalt(t, "lock_by_id_missing"))
				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}

// lockedTables は、fetch が行をロックするときに現れるべき表の名前です。ownCases は、fetch だけの正常系の場面です。
func assertBatchProductFetchContract(
	t *testing.T, testDB driver.DatabaseDriver,
	idPrefix, nameTag string, lockedTables []string, fetch batchProductFetch, ownCases ...func(*testing.T),
) {
	t.Helper()

	txm := testkit.NewTestTransactionRunner(t)
	lowID := idPrefix + "000000000001"
	highID := idPrefix + "000000000002"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数IDをまとめてID昇順で取得し非公開の商品も含める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 挿入順を id 降順にし、戻り値が挿入順ではなく id 昇順であることを検証する。
				insertProduct(ctx, t, testDB, highID, probeKeyword+"-"+nameTag+"-PUB", nil, 1999, statusInStock, categoryElectronics, new(base))
				insertProduct(ctx, t, testDB, lowID, probeKeyword+"-"+nameTag+"-UNPUB", nil, 2999, statusInStock, categoryElectronics, nil)

				got, err := fetch(ctx, []uuid.UUID{mustParse(t, highID), mustParse(t, lowID)})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, mustParse(t, lowID), got[0].ID())
				assert.Equal(t, mustParse(t, highID), got[1].ID())
				assert.Nil(t, got[0].PublishedAt())
				assert.Equal(t, "在庫あり", got[0].Status().Name())
				assert.Equal(t, "電子機器", got[0].Category().Name())
			})
		})

		t.Run("行をロックする表は、メソッドごとに決めた表だけになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := fetch(ctx, []uuid.UUID{seededProductID(ctx, t, testDB)})
				require.NoError(t, err)
				assert.Equal(t, lockedTables, rowLockedTables(ctx, t, testDB))
			})
		})

		t.Run("未存在のIDは結果から除外され件数が引数より少なくなる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				existing := idPrefix + "000000000003"
				insertProduct(
					ctx, t, testDB, existing, probeKeyword+"-"+nameTag+"-PARTIAL", nil,
					1999, statusInStock, categoryElectronics, new(base),
				)

				ids := []uuid.UUID{mustParse(t, existing), uuidtestkit.NewTestFromSalt(t, nameTag+"_missing")}
				got, err := fetch(ctx, ids)
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, mustParse(t, existing), got[0].ID())
			})
		})

		t.Run("空のID集合は空の結果を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := fetch(ctx, []uuid.UUID{})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("サブセント単価をNUMERIC精度を保ったまま取得する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				subcentID := idPrefix + "0000000000aa"
				// price=19.995（サブセント）を NUMERIC 列へ直接挿入し、価格スケールの往復を検証する。
				productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
					ID: mustParse(t, subcentID), Name: probeKeyword + "-" + nameTag + "-SUBCENT", Price: decimaltestkit.MustParse(t, "19.995"),
					Quantity: 10, StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), PublishedAt: &base,
				})

				got, err := fetch(ctx, []uuid.UUID{mustParse(t, subcentID)})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, "19.995", got[0].Price().String())
			})
		})

		for _, ownCase := range ownCases {
			ownCase(t)
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負値の価格は再構築不能としてErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				negativeID := idPrefix + "0000000000bb"
				// NUMERIC 列は負値を格納できるが、money.Price は非負不変条件を持つ。
				productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
					ID: mustParse(t, negativeID), Name: probeKeyword + "-" + nameTag + "-NEG", Price: decimaltestkit.MustParse(t, "-1"),
					Quantity: 10, StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), PublishedAt: &base,
				})

				_, err := fetch(ctx, []uuid.UUID{mustParse(t, negativeID)})
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := fetch(ctx, []uuid.UUID{mustParse(t, lowID)})
			assert.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_LockByIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	assertBatchProductFetchContract(
		t, testDB,
		"cccccccc-0000-4000-8001-", "LOCKS", []string{"products"}, repo.LockByIDs,
		func(t *testing.T) {
			t.Helper()

			t.Run("商品の行を、IDの昇順に並べる指定を付けてロックする", func(t *testing.T) {
				t.Parallel()

				logger, observed := logging.NewObservedTestLogger(t)
				db := testkit.NewIsolatedSchema(t, "products", "product_statuses", "product_categories").
					Open(t, logger, func(testkit.StatementRecord) {}, func(l *config.Loader) { l.Database.SlowQueryWarnThreshold = 0 })
				isolated := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: db}

				_, err := isolated.LockByIDs(t.Context(), []uuid.UUID{
					uuidtestkit.NewTestFromSalt(t, "lock_by_ids_order_1"), uuidtestkit.NewTestFromSalt(t, "lock_by_ids_order_2"),
				})
				require.NoError(t, err)

				entries := observed.FilterMessage("DB query completed").All()
				require.Len(t, entries, 2)
				assert.Contains(t, entries[0].ContextMap()[logging.RawQueryKey], `ORDER BY "products"."id" FOR UPDATE`)
			})
		},
	)
}

func Test_repository_UpdateStock(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	adjustedID := "dddddddd-0000-4000-8000-000000000001"
	conflictID := "dddddddd-0000-4000-8000-000000000002"
	untouchedID := "dddddddd-0000-4000-8000-000000000003"
	base := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在庫を更新すると採番後のversionを返しDBの行が更新される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, adjustedID, probeKeyword+"-STOCK", nil, 1999, statusInStock, categoryElectronics, new(base))

				entity, err := repo.LockByID(ctx, mustParse(t, adjustedID))
				require.NoError(t, err)
				before := entity.Quantity()
				require.Equal(t, 1, entity.Version())
				require.NoError(t, entity.AdjustStock(7))

				version, err := repo.UpdateStock(ctx, entity)
				require.NoError(t, err)
				assert.Equal(t, 2, version)

				got, err := repo.FindByID(ctx, mustParse(t, adjustedID))
				require.NoError(t, err)
				assert.Equal(t, before+7, got.Quantity())
				assert.Equal(t, 2, got.Version())
			})
		})

		t.Run("在庫・版・更新日時だけを更新し、ほかの列は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(
					ctx,
					t,
					testDB,
					untouchedID,
					probeKeyword+"-STOCK-KEEP",
					new("据え置きの説明"),
					1999,
					statusInStock,
					categoryElectronics,
					new(base),
				)

				entity, err := repo.LockByID(ctx, mustParse(t, untouchedID))
				require.NoError(t, err)
				require.NoError(t, entity.AdjustStock(1))

				// 公開中かつ廃番の行はエンティティへ復元できないので、読んだ後に、NULL にできる列をすべて埋める。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err = q.Product.WithContext(driver.WithQueryName(ctx, "product.test_fill_nullable")).
					Where(q.Product.ID.Eq(mustParse(t, untouchedID))).
					UpdateSimple(
						q.Product.CreatedAt.Value(testCreatedAt), q.Product.UpdatedAt.Value(testCreatedAt.Add(time.Hour)),
						q.Product.DiscontinuedAt.Value(testCreatedAt.Add(time.Hour)), q.Product.StockWarningThreshold.Value(7),
					)
				require.NoError(t, err)
				want := takeProductRow(ctx, t, testDB, mustParse(t, untouchedID))

				_, err = repo.UpdateStock(ctx, entity)
				require.NoError(t, err)

				got := takeProductRow(ctx, t, testDB, mustParse(t, untouchedID))
				assert.Equal(t, requireTransactionTime(ctx, t, testDB), got.UpdatedAt)
				want.Quantity, want.LockVersion, want.UpdatedAt = got.Quantity, got.LockVersion, got.UpdatedAt
				assert.Equal(t, want, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古いversionを持つエンティティの在庫更新はErrVersionConflictを返しDBの行を変更しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProduct(ctx, t, testDB, conflictID, probeKeyword+"-STOCK-CONFLICT", nil, 1999, statusInStock, categoryElectronics, new(base))

				stale, err := repo.FindByID(ctx, mustParse(t, conflictID))
				require.NoError(t, err)
				require.NoError(t, stale.AdjustStock(3))

				// 取得後に他トランザクションが更新し、DB 側のバージョンだけが進んだ状態を再現する。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err = q.Product.WithContext(driver.WithQueryName(ctx, "product.test_adjust_by_other")).
					Where(q.Product.ID.Eq(mustParse(t, conflictID))).
					UpdateSimple(q.Product.Quantity.Add(100), q.Product.LockVersion.Add(1))
				require.NoError(t, err)

				version, err := repo.UpdateStock(ctx, stale)
				require.ErrorIs(t, err, domainproduct.ErrVersionConflict)
				require.NotErrorIs(t, err, apperror.ErrNotFound)
				assert.Equal(t, 0, version)

				got, err := repo.FindByID(ctx, mustParse(t, conflictID))
				require.NoError(t, err)
				assert.Equal(t, 110, got.Quantity())
				assert.Equal(t, 2, got.Version())
			})
		})

		t.Run("ID の行が無ければ ErrVersionConflict を返し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			isolated := newIsolatedRepository(t, "products", "product_images")
			insertProduct(
				ctx, t, isolated.db, conflictID, probeKeyword+"-OTHER", nil, 1999, statusInStock, categoryElectronics, new(base),
			)
			before := findAllProductRows(ctx, t, isolated.db)

			version, err := isolated.UpdateStock(ctx, reconstructWithVersion(t, "update_stock_missing_id", 1))
			require.ErrorIs(t, err, domainproduct.ErrVersionConflict)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
			assert.Equal(t, 0, version)
			assert.Equal(t, before, findAllProductRows(ctx, t, isolated.db))
		})

		t.Run("DB のエラーは、競合ではなく、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			version, err := newIsolatedRepository(t).UpdateStock(t.Context(), reconstructWithVersion(t, "update_stock_undefined_table", 1))
			assert.Equal(t, 0, version)
			requireUndefinedTable(t, err)
			require.NotErrorIs(t, err, domainproduct.ErrVersionConflict)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化され衝突とは区別される", func(t *testing.T) {
			t.Parallel()

			id := uuidtestkit.NewTestFromSalt(t, "update_stock_canceled_id")
			statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
			require.NoError(t, err)
			categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
			require.NoError(t, err)
			price, err := money.NewPrice(decimal.FromInt(100))
			require.NoError(t, err)
			entity, err := domainproduct.New(id, domainproduct.Attributes{
				Name:     "キャンセル商品",
				Price:    price,
				Quantity: 1,
				Status:   statusRef,
				Category: categoryRef,
			}, testCreatedAt)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			version, err := repo.UpdateStock(ctx, entity)
			assert.Equal(t, 0, version)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, domainproduct.ErrVersionConflict)
		})

		t.Run("versionがINTEGER列に収まらない場合、クエリを発行せずオーバーフローエラーを返す", func(t *testing.T) {
			t.Parallel()

			entity := reconstructWithVersion(t, "update_stock_version_overflow_id", math.MaxInt32+1)

			version, err := repo.UpdateStock(context.Background(), entity)
			assert.Equal(t, 0, version)
			require.ErrorIs(t, err, safecast.ErrOverflow)
		})
	})
}

func Test_repository_UpdateStock_concurrentRowLock(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	lt := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: lt, db: testDB}

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	// commit する専用行のため、rollback 前提の他テストが使う ID・keyword とは重ならない値にする。
	productID := mustParse(t, "9a592000-0000-4000-8000-000000000001")

	t.Cleanup(func() {
		require.NoError(t, txm.Do(context.Background(), func(ctx context.Context) error {
			return deleteProduct(ctx, testDB, productID)
		}))
	})

	// 両 tx から見える commit 済みの在庫 10・バージョン 1 の行を用意する。
	require.NoError(t, txm.Do(context.Background(), func(ctx context.Context) error {
		require.NoError(t, deleteProduct(ctx, testDB, productID))
		insertProduct(ctx, t, testDB, productID.String(), "STOCKCONCURRENT592",
			nil, 1999, statusInStock, categoryElectronics, nil)
		return nil
	}))

	holderLocked := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)

	var once sync.Once
	rel := func() { once.Do(func() { close(release) }) }
	t.Cleanup(rel) // 失敗時も保持側 goroutine をリークさせない

	go func() {
		holderDone <- txm.Do(context.Background(), func(ctx context.Context) error {
			entity, err := repo.LockByID(ctx, productID)
			if err != nil {
				return err
			}
			close(holderLocked)
			<-release
			if err = entity.AdjustStock(5); err != nil {
				return err
			}
			_, err = repo.UpdateStock(ctx, entity)
			return err
		})
	}()

	select {
	case <-holderLocked:
	case err := <-holderDone:
		require.NoError(t, err, "保持側 tx がロック取得前に失敗した")
		return
	}

	timeoutErr := txm.Do(context.Background(), func(ctx context.Context) error {
		if err := testkit.SetLocal(ctx, testDB, testkit.LocalSetting{Name: "lock_timeout", Value: "50ms"}); err != nil {
			return err
		}
		_, err := repo.LockByID(ctx, productID)
		return err
	})
	require.ErrorIs(t, timeoutErr, apperror.ErrUnavailable, "ロック待ちのタイムアウト(55P03)は待てば解消しうる一時障害として扱う")
	assert.True(t, pgerror.IsLockNotAvailable(timeoutErr), "ErrUnavailable は 40001 / 40P01 / 57014 とも共有するため、待ち合わせが 55P03 で失敗したことまで固定する")
	require.NotErrorIs(t, timeoutErr, apperror.ErrInternal, "サーバ内部エラー(500)として露出させない")

	contenderDone := make(chan error, 1)
	go func() {
		contenderDone <- txm.Do(context.Background(), func(ctx context.Context) error {
			entity, err := repo.LockByID(ctx, productID)
			if err != nil {
				return err
			}
			assert.Equal(t, 15, entity.Quantity(), "後続 tx は先行 tx の更新後の在庫を読む")
			if err = entity.AdjustStock(-3); err != nil {
				return err
			}
			_, err = repo.UpdateStock(ctx, entity)
			return err
		})
	}()

	rel()
	require.NoError(t, <-holderDone)
	require.NoError(t, <-contenderDone)

	got, err := repo.FindByID(context.Background(), productID)
	require.NoError(t, err)
	assert.Equal(t, 12, got.Quantity(), "両 tx の増減が失われず合成される")
	assert.Equal(t, 3, got.Version(), "在庫更新のたびにバージョンが進む")
}

func Test_repository_Count(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}
	price := decimal.FromInt(100)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開商品は総数と公開数の双方を増やし非公開は総数のみを増やす", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				before, err := repo.Count(ctx)
				require.NoError(t, err)

				q := query.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "test.create_products")).
					Omit(q.Product.LockVersion, q.Product.CreatedAt, q.Product.UpdatedAt).
					Create(
						&model.Product{
							ID: mustParse(t, "e1000000-0000-4000-8000-000000000001"), Name: "集計対象の公開商品", Price: price,
							StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), PublishedAt: new(time.Now()),
						},
						&model.Product{
							ID: mustParse(t, "e1000000-0000-4000-8000-000000000002"), Name: "集計対象の非公開商品", Price: price,
							StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
						},
					))

				after, err := repo.Count(ctx)
				require.NoError(t, err)

				assert.Equal(t, before.Total+2, after.Total)
				assert.Equal(t, before.Published+1, after.Published)
			})
		})

		t.Run("商品が 1 件も無い場合、エラーにせず総数も公開数も 0 を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTxE(func(ctx context.Context) error {
				if err := testkit.TruncateCascade(ctx, testDB, "products"); err != nil {
					return err
				}

				got, err := repo.Count(ctx)
				require.NoError(t, err)
				assert.Zero(t, got)

				return nil
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.Count(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Zero(t, got.Total)
		})
	})
}

func insertStockProduct(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver,
	id, name string, quantity int32, threshold *int32, publishedAt *time.Time,
) {
	t.Helper()
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: mustParse(t, id), Name: name, Price: decimal.FromInt(1000), Quantity: quantity, StockWarningThreshold: threshold,
		StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics), PublishedAt: publishedAt,
	})
}

// insertNegativePriceLowStockProduct は、在庫僅少の条件を満たしつつ価格が負数の行を挿入するヘルパーです。
func insertNegativePriceLowStockProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id string) {
	t.Helper()
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: mustParse(t, id), Name: "在庫僅少-価格不正", Price: decimal.FromInt(-1), StockWarningThreshold: new(int32(100)),
		StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
	})
}

func Test_repository_FindAllLowStock(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	// seed 済み商品にも在庫僅少行が含まれるため、検証は挿入した probe 行に絞り込んで行う。
	const (
		below       = "ffffffff-0000-4000-8000-000000000001" // quantity(50) < threshold(100)
		unpublished = "ffffffff-0000-4000-8000-000000000002" // quantity(55) < threshold(100) / 未公開
		tieLow      = "ffffffff-0000-4000-8000-000000000003" // quantity(60) / id 小
		tieHigh     = "ffffffff-0000-4000-8000-000000000004" // quantity(60) / id 大
		equal       = "ffffffff-0000-4000-8000-000000000005" // quantity(100) == threshold(100)
		above       = "ffffffff-0000-4000-8000-000000000006" // quantity(101) > threshold(100)
		noThreshold = "ffffffff-0000-4000-8000-000000000007" // threshold 未設定 / 在庫 0
	)
	// probeLimit は、挿入した probe 行が seed 行に押し出されない十分な取得件数です。
	const probeLimit = 1000

	publishedAt := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	insertProbeSet := func(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
		t.Helper()
		insertStockProduct(ctx, t, db, below, "在庫僅少-閾値未満", 50, new(int32(100)), &publishedAt)
		insertStockProduct(ctx, t, db, unpublished, "在庫僅少-未公開", 55, new(int32(100)), nil)
		insertStockProduct(ctx, t, db, tieLow, "在庫僅少-同数A", 60, new(int32(100)), &publishedAt)
		insertStockProduct(ctx, t, db, tieHigh, "在庫僅少-同数B", 60, new(int32(100)), &publishedAt)
		insertStockProduct(ctx, t, db, equal, "在庫僅少-閾値ちょうど", 100, new(int32(100)), &publishedAt)
		insertStockProduct(ctx, t, db, above, "在庫十分-閾値超過", 101, new(int32(100)), &publishedAt)
		insertStockProduct(ctx, t, db, noThreshold, "閾値未設定-在庫ゼロ", 0, nil, &publishedAt)
	}

	// probeIDs は、取得結果から probe 行だけを挿入順ではなく取得順で抜き出します。
	probeIDs := func(t *testing.T, products domainproduct.Products) []uuid.UUID {
		t.Helper()
		probes := map[uuid.UUID]struct{}{
			mustParse(t, below): {}, mustParse(t, unpublished): {}, mustParse(t, tieLow): {},
			mustParse(t, tieHigh): {}, mustParse(t, equal): {}, mustParse(t, above): {},
			mustParse(t, noThreshold): {},
		}
		var ids []uuid.UUID
		for _, p := range products {
			if _, ok := probes[p.ID()]; ok {
				ids = append(ids, p.ID())
			}
		}
		return ids
	}

	// findProbe は、取得結果から指定 ID の probe 行を 1 件取り出します。
	findProbe := func(t *testing.T, products domainproduct.Products, id string) *domainproduct.Product {
		t.Helper()
		for _, p := range products {
			if p.ID() == mustParse(t, id) {
				return p
			}
		}
		return nil
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閾値以下の商品のみを在庫昇順同数はID昇順で返し閾値超過と閾値未設定は返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				actual, err := repo.FindAllLowStock(ctx, probeLimit)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{
					mustParse(t, below),
					mustParse(t, unpublished),
					mustParse(t, tieLow),
					mustParse(t, tieHigh),
					mustParse(t, equal),
				}, probeIDs(t, actual))
			})
		})

		t.Run("未公開商品も在庫僅少であれば返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				actual, err := repo.FindAllLowStock(ctx, probeLimit)
				require.NoError(t, err)

				found := findProbe(t, actual, unpublished)
				require.NotNil(t, found)
				assert.Nil(t, found.PublishedAt())
			})
		})

		t.Run("ステータス名とカテゴリ名を結合して復元する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				actual, err := repo.FindAllLowStock(ctx, probeLimit)
				require.NoError(t, err)

				found := findProbe(t, actual, below)
				require.NotNil(t, found)
				// SQL の結合エイリアス取り違え（status / category の名称入れ替わり）を検出するため、異なる 2 値で検証する。
				assert.Equal(t, mustParse(t, statusInStock), found.Status().ID())
				assert.Equal(t, "在庫あり", found.Status().Name())
				assert.Equal(t, mustParse(t, categoryElectronics), found.Category().ID())
				assert.Equal(t, "電子機器", found.Category().Name())
			})
		})

		t.Run("在庫僅少商品の有効な画像だけを表示順に返す", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)
				insertProductImagesForRead(ctx, t, testDB, mustParse(t, below))

				products, err := repo.FindAllLowStock(ctx, probeLimit)
				require.NoError(t, err)
				got := findProbe(t, products, below)
				require.NotNil(t, got)
				images := got.Images()
				require.Len(t, images, 2)
				assert.Equal(t, "products/read-first.png", images[0].ImagePath())
				assert.Equal(t, "products/read-last.png", images[1].ImagePath())
			})
		})

		t.Run("limitが0の場合は空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				actual, err := repo.FindAllLowStock(ctx, 0)
				require.NoError(t, err)
				assert.Empty(t, actual)
			})
		})

		t.Run("limitで取得件数が打ち切られる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				actual, err := repo.FindAllLowStock(ctx, 3)
				require.NoError(t, err)
				assert.Len(t, actual, 3)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			actual, err := repo.FindAllLowStock(ctx, 10)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, actual)
		})

		t.Run("limitが負数の場合、ErrInternalを返し、同じtxを続けられる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindAllLowStock(ctx, -1)

				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrInternal)

				_, err = testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
			})
		})

		t.Run("不正な行(価格が負数)が含まれるとデータ不整合としてErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertNegativePriceLowStockProduct(ctx, t, testDB, "ffffffff-0000-4000-8000-0000000000e1")

				actual, err := repo.FindAllLowStock(ctx, probeLimit)
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
				require.NotErrorIs(t, err, money.ErrNegativePrice)
			})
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

func Test_repository_FindByIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	// 他の tx のロックを待たないことは、Test_findByIDsDoesNotWaitForRowLocks が検証する。
	assertBatchProductFetchContract(
		t, testDB,
		"cccccccc-0000-4000-8002-", "FINDS", []string{}, repo.FindByIDs,
		func(t *testing.T) {
			t.Helper()
			assertProductImagesPreloaded(t, "product.find_by_ids",
				func(ctx context.Context, repo domainproduct.Repository, _ string, ids []uuid.UUID) (domainproduct.Products, error) {
					return repo.FindByIDs(ctx, ids)
				})
		},
	)
}

func Test_repository_FindAllList(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	// seed より確実に新しい固定時刻。id の大小でタイブレークを検証するため tie ペアを含む。
	base := time.Date(2099, time.February, 1, 0, 0, 0, 0, time.UTC)
	tieHigh := "eeeeeeee-1111-4000-8000-000000000002"
	tieLow := "eeeeeeee-1111-4000-8000-000000000001"
	mid := "eeeeeeee-1111-4000-8000-000000000003"    // base-1h・未公開
	oldest := "eeeeeeee-1111-4000-8000-000000000004" // base-2h
	allKeyword := "findalllist-probe"

	insertProbeSet := func(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
		t.Helper()
		insertProductAt(ctx, t, db, tieHigh, allKeyword+"-A", new(base), base)
		insertProductAt(ctx, t, db, tieLow, allKeyword+"-B", nil, base)
		insertProductAt(ctx, t, db, mid, allKeyword+"-C", nil, base.Add(-time.Hour))
		insertProductAt(ctx, t, db, oldest, allKeyword+"-D", new(base), base.Add(-2*time.Hour))
	}

	probeFilter := func(t *testing.T) domainproduct.SearchFilter {
		t.Helper()
		price := mustPriceFilter(t)
		quantity := int32(10)
		return domainproduct.SearchFilter{
			Keyword:     new(allKeyword),
			MinPrice:    &price,
			MaxPrice:    &price,
			MinQuantity: &quantity,
			MaxQuantity: &quantity,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		assertProductImagesPreloaded(t, "product.find_all_list",
			func(ctx context.Context, repo domainproduct.Repository, keyword string, _ []uuid.UUID) (domainproduct.Products, error) {
				return repo.FindAllList(ctx, domainproduct.AllListParams{Keyword: &keyword, Limit: 2})
			})

		t.Run("降順で先頭ページとafter境界がkeyset安定順に次ページを返し未公開行も含まれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				// 先頭ページ(limit=2): 登録日時降順・id降順で tieHigh, tieLow。
				firstPage, err := repo.FindAllList(ctx, domainproduct.AllListParams{
					SearchFilter: probeFilter(t),
					Limit:        2,
					Ascending:    false,
				})
				require.NoError(t, err)
				require.Len(t, firstPage, 2)
				assert.Equal(t, mustParse(t, tieHigh), firstPage[0].ID())
				assert.Equal(t, mustParse(t, tieLow), firstPage[1].ID())
				// 2 件目は published_at=NULL であり、公開済み限定の一覧では現れない行。
				assert.Nil(t, firstPage[1].PublishedAt())

				// 次ページ: 直前ページ末尾 (created_at, id) を境界に mid, oldest。
				afterCreatedAt := firstPage[1].CreatedAt()
				afterID := firstPage[1].ID()
				nextPage, err := repo.FindAllList(ctx, domainproduct.AllListParams{
					SearchFilter:   probeFilter(t),
					Limit:          2,
					Ascending:      false,
					AfterCreatedAt: &afterCreatedAt,
					AfterID:        &afterID,
				})
				require.NoError(t, err)
				require.Len(t, nextPage, 2)
				assert.Equal(t, mustParse(t, mid), nextPage[0].ID())
				assert.Equal(t, mustParse(t, oldest), nextPage[1].ID())
			})
		})

		t.Run("昇順は降順の逆順で同じ母集団を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				asc, err := repo.FindAllList(ctx, domainproduct.AllListParams{
					SearchFilter: probeFilter(t),
					Limit:        4,
					Ascending:    true,
				})
				require.NoError(t, err)
				require.Len(t, asc, 4)
				assert.Equal(t, mustParse(t, oldest), asc[0].ID())
				assert.Equal(t, mustParse(t, mid), asc[1].ID())
				assert.Equal(t, mustParse(t, tieLow), asc[2].ID())
				assert.Equal(t, mustParse(t, tieHigh), asc[3].ID())
			})
		})

		t.Run("絞り込み条件に一致しない行は返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProbeSet(ctx, t, testDB)

				filter := probeFilter(t)
				filter.Keyword = new(allKeyword + "-C")
				actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{
					SearchFilter: filter,
					Limit:        10,
					Ascending:    false,
				})
				require.NoError(t, err)
				require.Len(t, actual, 1)
				assert.Equal(t, mustParse(t, mid), actual[0].ID())
			})
		})

		t.Run("昇順で、日時が同じ商品を1件ずつ最後のページまで重複も漏れもなく返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				low, middle := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				high := newSearchProbe(probeIDs[2], probeKeyword+"-3")
				// 公開日時だけを ID と違う順にして、公開日時でページを送る誤りを見つけられるようにします。
				low.publishedAt, high.publishedAt = new(searchBase.Add(time.Hour)), new(searchBase.Add(2*time.Hour))
				insertSearchProbes(ctx, t, testDB, middle, low, high)

				params := domainproduct.AllListParams{
					Keyword:   new(probeKeyword),
					Limit:     1,
					Ascending: true,
				}
				assertSinglePages(
					t,
					[]string{probeIDs[0], probeIDs[1], probeIDs[2]},
					func(last *domainproduct.Product) (domainproduct.Products, error) {
						if last != nil {
							params.AfterCreatedAt, params.AfterID = new(last.CreatedAt()), new(last.ID())
						}
						return repo.FindAllList(ctx, params)
					},
				)
			})
		})

		t.Run("降順で、日時が同じ商品を1件ずつ最後のページまで重複も漏れもなく返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				low, middle := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				high := newSearchProbe(probeIDs[2], probeKeyword+"-3")
				// 公開日時だけを ID と違う順にして、公開日時でページを送る誤りを見つけられるようにします。
				low.publishedAt, high.publishedAt = new(searchBase.Add(time.Hour)), new(searchBase.Add(2*time.Hour))
				insertSearchProbes(ctx, t, testDB, middle, low, high)

				params := domainproduct.AllListParams{
					Keyword:   new(probeKeyword),
					Limit:     1,
					Ascending: false,
				}
				assertSinglePages(
					t,
					[]string{probeIDs[2], probeIDs[1], probeIDs[0]},
					func(last *domainproduct.Product) (domainproduct.Products, error) {
						if last != nil {
							params.AfterCreatedAt, params.AfterID = new(last.CreatedAt()), new(last.ID())
						}
						return repo.FindAllList(ctx, params)
					},
				)
			})
		})

		t.Run("limitが0の場合、0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertSearchProbes(ctx, t, testDB, newSearchProbe(probeIDs[0], probeKeyword))

				actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{Limit: 0})
				require.NoError(t, err)
				assert.NotNil(t, actual)
				assert.Empty(t, actual)
			})
		})

		t.Run("商品ごとに、自分の状態とカテゴリの名前と画像と、NULLになり得る項目を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first, second := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				second.statusID, second.categoryID = statusOutOfStock, categoryBooks
				discontinuedAt := searchBase.Add(time.Hour)
				second.description, second.threshold = new("説明"), new(int32(3))
				second.publishedAt, second.discontinuedAt = nil, &discontinuedAt
				insertSearchProbes(ctx, t, testDB, first, second)
				insertProbeImages(ctx, t, testDB, first, second)

				actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{
					Keyword: new(probeKeyword), Limit: 10, Ascending: true,
				})
				require.NoError(t, err)
				require.Len(t, actual, 2)
				assertOwnMastersAndImage(ctx, t, testDB, first, actual[0])
				assertOwnMastersAndImage(ctx, t, testDB, second, actual[1])
				assert.Nil(t, actual[0].Description())
				assert.Nil(t, actual[0].StockWarningThreshold())
				assert.Nil(t, actual[0].DiscontinuedAt())
				assert.Equal(t, new("説明"), actual[1].Description())
				assert.Equal(t, new(3), actual[1].StockWarningThreshold())
				assert.Nil(t, actual[1].PublishedAt())
				require.NotNil(t, actual[1].DiscontinuedAt())
				assert.True(t, discontinuedAt.Equal(*actual[1].DiscontinuedAt()))
			})
		})

		t.Run("カテゴリと状態のコードと廃番の、すべてに一致する未公開の商品だけを対象にする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				hit, otherCategory := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				otherStatus, live := newSearchProbe(probeIDs[2], probeKeyword+"-3"), newSearchProbe(probeIDs[3], probeKeyword+"-4")
				hit.publishedAt, otherCategory.publishedAt, otherStatus.publishedAt = nil, nil, nil
				hit.discontinuedAt, otherCategory.discontinuedAt, otherStatus.discontinuedAt = &searchBase, &searchBase, &searchBase
				otherCategory.categoryID, otherStatus.statusID = categoryBooks, statusOutOfStock
				draft := newSearchProbe(probeIDs[4], probeKeyword+"-5")
				draft.publishedAt = nil
				insertSearchProbes(ctx, t, testDB, hit, otherCategory, otherStatus, live, draft)

				filter := domainproduct.SearchFilter{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{categoryCodeElectronics},
					StatusCodes:   []int16{statusCodeInStock},
					Discontinued:  new(true),
				}
				actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{SearchFilter: filter, Limit: 10})
				require.NoError(t, err)
				require.Len(t, actual, 1)
				assert.Equal(t, mustParse(t, hit.id), actual[0].ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{Limit: -1})
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.FindAllList(ctx, domainproduct.AllListParams{Limit: 1})
			assert.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_CountAll(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	base := time.Date(2099, time.March, 1, 0, 0, 0, 0, time.UTC)
	countKeyword := "countall-probe"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開を含めて数え、公開済み限定の件数より多くなる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProductAt(ctx, t, testDB, "eeeeeeee-2222-4000-8000-000000000001",
					countKeyword+"-A", new(base), base)
				insertProductAt(ctx, t, testDB, "eeeeeeee-2222-4000-8000-000000000002",
					countKeyword+"-B", nil, base)

				price := mustPriceFilter(t)
				quantity := int32(10)
				filter := domainproduct.SearchFilter{
					Keyword:     new(countKeyword),
					MinPrice:    &price,
					MaxPrice:    &price,
					MinQuantity: &quantity,
					MaxQuantity: &quantity,
				}

				all, err := repo.CountAll(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, int64(2), all)

				published, err := repo.CountPublished(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, int64(1), published)
			})
		})

		t.Run("一致する行が無い場合は0を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.CountAll(ctx, domainproduct.SearchFilter{
					Keyword: new("countall-no-such-keyword"),
				})
				require.NoError(t, err)
				assert.Equal(t, int64(0), actual)
			})
		})

		t.Run("カテゴリか状態のコードの片方だけでも絞り込む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				hit, otherCategory := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				firstStatus, secondStatus := newSearchProbe(probeIDs[2], probeKeyword+"-3"), newSearchProbe(probeIDs[3], probeKeyword+"-4")
				otherCategory.categoryID = categoryBooks
				firstStatus.statusID, secondStatus.statusID = statusOutOfStock, statusOutOfStock
				insertSearchProbes(ctx, t, testDB, hit, otherCategory, firstStatus, secondStatus)

				byCategory, err := repo.CountAll(ctx, domainproduct.SearchFilter{
					Keyword: new(probeKeyword), CategoryCodes: []int16{categoryCodeBooks},
				})
				require.NoError(t, err)
				assert.Equal(t, int64(1), byCategory)

				byStatus, err := repo.CountAll(ctx, domainproduct.SearchFilter{
					Keyword: new(probeKeyword), StatusCodes: []int16{statusCodeOutOfStock},
				})
				require.NoError(t, err)
				assert.Equal(t, int64(2), byStatus)
			})
		})

		t.Run("カテゴリと状態のコードと廃番の、すべてに一致する未公開の商品だけを対象にする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				hit, otherCategory := newSearchProbe(probeIDs[0], probeKeyword+"-1"), newSearchProbe(probeIDs[1], probeKeyword+"-2")
				otherStatus, live := newSearchProbe(probeIDs[2], probeKeyword+"-3"), newSearchProbe(probeIDs[3], probeKeyword+"-4")
				hit.publishedAt, otherCategory.publishedAt, otherStatus.publishedAt = nil, nil, nil
				hit.discontinuedAt, otherCategory.discontinuedAt, otherStatus.discontinuedAt = &searchBase, &searchBase, &searchBase
				otherCategory.categoryID, otherStatus.statusID = categoryBooks, statusOutOfStock
				draft := newSearchProbe(probeIDs[4], probeKeyword+"-5")
				draft.publishedAt = nil
				insertSearchProbes(ctx, t, testDB, hit, otherCategory, otherStatus, live, draft)

				filter := domainproduct.SearchFilter{
					Keyword:       new(probeKeyword),
					CategoryCodes: []int16{categoryCodeElectronics},
					StatusCodes:   []int16{statusCodeInStock},
					Discontinued:  new(true),
				}
				actual, err := repo.CountAll(ctx, filter)
				require.NoError(t, err)
				assert.Equal(t, int64(1), actual)
			})
		})

		t.Run("コードの条件が無ければ、状態とカテゴリの表を読まずに数える", func(t *testing.T) {
			t.Parallel()

			assertCountMasterReads(t, testDB, repo.CountAll)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.CountAll(ctx, domainproduct.SearchFilter{})
			assert.Zero(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("コードの条件があっても、キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.CountAll(ctx, domainproduct.SearchFilter{CategoryCodes: []int16{categoryCodeElectronics}})
			assert.Zero(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
