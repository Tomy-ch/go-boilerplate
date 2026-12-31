package product

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// searchBase は、検索の試験の基準の日時です。
var searchBase = time.Date(2099, time.April, 1, 0, 0, 0, 0, time.UTC)

// probeIDs は、検索の試験で使う、小さい順の ID です。
var probeIDs = []string{
	"eeeeeeee-3333-4000-8000-000000000001",
	"eeeeeeee-3333-4000-8000-000000000002",
	"eeeeeeee-3333-4000-8000-000000000003",
	"eeeeeeee-3333-4000-8000-000000000004",
	"eeeeeeee-3333-4000-8000-000000000005",
}

// searchProbe は、検索の試験で挿入する商品です。
type searchProbe struct {
	id             string
	name           string
	description    *string
	price          string
	quantity       int32
	threshold      *int32
	statusID       string
	categoryID     string
	publishedAt    *time.Time
	createdAt      time.Time
	discontinuedAt *time.Time
}

func newSearchProbe(id, name string) searchProbe {
	return searchProbe{
		id: id, name: name, price: "1000", quantity: 10,
		statusID: statusInStock, categoryID: categoryElectronics,
		publishedAt: new(searchBase), createdAt: searchBase,
	}
}

func insertSearchProbes(ctx context.Context, t *testing.T, db driver.DatabaseDriver, probes ...searchProbe) {
	t.Helper()
	for _, p := range probes {
		productfixture.InsertProduct(ctx, t, db, productfixture.Product{
			ID: mustParse(t, p.id), Name: p.name, Description: p.description, Price: decimaltestkit.MustParse(t, p.price),
			Quantity: p.quantity, StockWarningThreshold: p.threshold,
			StatusID: mustParse(t, p.statusID), CategoryID: mustParse(t, p.categoryID),
			PublishedAt: p.publishedAt, CreatedAt: p.createdAt, DiscontinuedAt: p.discontinuedAt,
		})
	}
}

func mustPrice(t *testing.T, s string) *money.Price {
	t.Helper()
	amount, err := decimal.Parse(s)
	require.NoError(t, err)
	price, err := money.NewPrice(amount)
	require.NoError(t, err)
	return &price
}

func allProbeIDs(t *testing.T) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, len(probeIDs))
	for i, id := range probeIDs {
		ids[i] = mustParse(t, id)
	}
	return ids
}

func namesOf(rows []*model.Product) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names
}

// matchedNames は、probes を挿入し、そのうち productConditions(f) に一致したものの名前を返します。
// probes の id は probeIDs から選びます。ほかの id の商品は、条件に一致しても返りません。
func matchedNames(t *testing.T, f domainproduct.SearchFilter, probes ...searchProbe) []string {
	t.Helper()
	testDB := testkit.NewTestDB(t)
	var names []string
	testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
		insertSearchProbes(ctx, t, testDB, probes...)
		q := query.Use(driver.Gorm(ctx, testDB))
		rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_conditions")).
			Where(q.Product.ID.In(allProbeIDs(t)...)).
			Where(productConditions(q, f)...).
			Find()
		require.NoError(t, err)
		names = namesOf(rows)
	})
	return names
}

// boundaryProbes は、同じ日時の 3 件と、その 1 マイクロ秒前と後の商品です。
// 前の商品に大きい ID を、後の商品に小さい ID を付け、日時より先に ID で比べる誤りを見つけられるようにします。
// 同じ日時の商品の名前は、ID と違う順に並ぶものにします。
func boundaryProbes() []searchProbe {
	probes := []searchProbe{
		newSearchProbe(probeIDs[4], "前"),
		newSearchProbe(probeIDs[1], "同時刻の小"),
		newSearchProbe(probeIDs[2], "同時刻の中"),
		newSearchProbe(probeIDs[3], "同時刻の大"),
		newSearchProbe(probeIDs[0], "後"),
	}
	before, after := searchBase.Add(-time.Microsecond), searchBase.Add(time.Microsecond)
	probes[0].publishedAt, probes[0].createdAt = &before, before
	probes[4].publishedAt, probes[4].createdAt = &after, after
	return probes
}

// assertAfterContract は、続きのページの条件が、日時と ID の境目で商品を分けることを検証します。
func assertAfterContract(t *testing.T, matched func(t *testing.T, p searchPage) []string) {
	t.Helper()

	t.Run("昇順では、後の日時と、同じ日時でIDの大きい商品を返す", func(t *testing.T) {
		t.Parallel()

		p := searchPage{ascending: true, afterAt: &searchBase, afterID: new(mustParse(t, probeIDs[2]))}
		assert.ElementsMatch(t, []string{"同時刻の大", "後"}, matched(t, p))
	})

	t.Run("降順では、前の日時と、同じ日時でIDの小さい商品を返す", func(t *testing.T) {
		t.Parallel()

		p := searchPage{afterAt: &searchBase, afterID: new(mustParse(t, probeIDs[2]))}
		assert.ElementsMatch(t, []string{"同時刻の小", "前"}, matched(t, p))
	})

	t.Run("日時だけでは絞り込まない", func(t *testing.T) {
		t.Parallel()

		assert.Len(t, matched(t, searchPage{afterAt: &searchBase}), len(probeIDs))
	})

	t.Run("IDだけでは絞り込まない", func(t *testing.T) {
		t.Parallel()

		p := searchPage{afterID: new(mustParse(t, probeIDs[2]))}
		assert.Len(t, matched(t, p), len(probeIDs))
	})
}

func clearPublishedAt(probes []searchProbe) {
	for i := range probes {
		probes[i].publishedAt = nil
	}
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0は通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもctxが取り消し済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrCanceled)
		})
	})
}

func Test_productConditions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件が無ければ、廃番の商品も含めて絞り込まない", func(t *testing.T) {
			t.Parallel()

			live, ended := newSearchProbe(probeIDs[0], "販売中"), newSearchProbe(probeIDs[1], "廃番")
			ended.discontinuedAt = &searchBase
			actual := matchedNames(t, domainproduct.SearchFilter{}, live, ended)
			assert.ElementsMatch(t, []string{"販売中", "廃番"}, actual)
		})

		t.Run("カテゴリIDが一致する商品だけを返す", func(t *testing.T) {
			t.Parallel()

			hit, miss := newSearchProbe(probeIDs[0], "一致"), newSearchProbe(probeIDs[1], "不一致")
			hit.categoryID = categoryBooks
			f := domainproduct.SearchFilter{CategoryID: new(mustParse(t, categoryBooks))}
			assert.Equal(t, []string{"一致"}, matchedNames(t, f, hit, miss))
		})

		t.Run("状態IDが一致する商品だけを返す", func(t *testing.T) {
			t.Parallel()

			hit, miss := newSearchProbe(probeIDs[0], "一致"), newSearchProbe(probeIDs[1], "不一致")
			hit.statusID = statusOutOfStock
			f := domainproduct.SearchFilter{StatusID: new(mustParse(t, statusOutOfStock))}
			assert.Equal(t, []string{"一致"}, matchedNames(t, f, hit, miss))
		})

		t.Run("在庫数の下限は境目を含む", func(t *testing.T) {
			t.Parallel()

			edge, inside := newSearchProbe(probeIDs[0], "境目"), newSearchProbe(probeIDs[1], "範囲の中")
			outside := newSearchProbe(probeIDs[2], "範囲の外")
			edge.quantity, inside.quantity, outside.quantity = 10, 11, 9
			f := domainproduct.SearchFilter{MinQuantity: new(int32(10))}
			assert.ElementsMatch(t, []string{"境目", "範囲の中"}, matchedNames(t, f, edge, inside, outside))
		})

		t.Run("在庫数の上限は境目を含む", func(t *testing.T) {
			t.Parallel()

			edge, inside := newSearchProbe(probeIDs[0], "境目"), newSearchProbe(probeIDs[1], "範囲の中")
			outside := newSearchProbe(probeIDs[2], "範囲の外")
			edge.quantity, inside.quantity, outside.quantity = 10, 9, 11
			f := domainproduct.SearchFilter{MaxQuantity: new(int32(10))}
			assert.ElementsMatch(t, []string{"境目", "範囲の中"}, matchedNames(t, f, edge, inside, outside))
		})

		t.Run("価格の下限は、丸めずに境目を含む", func(t *testing.T) {
			t.Parallel()

			edge, inside := newSearchProbe(probeIDs[0], "境目"), newSearchProbe(probeIDs[1], "範囲の中")
			outside := newSearchProbe(probeIDs[2], "範囲の外")
			edge.price, inside.price, outside.price = "19.995", "19.996", "19.994"
			f := domainproduct.SearchFilter{MinPrice: mustPrice(t, "19.995")}
			assert.ElementsMatch(t, []string{"境目", "範囲の中"}, matchedNames(t, f, edge, inside, outside))
		})

		t.Run("価格の上限は、丸めずに境目を含む", func(t *testing.T) {
			t.Parallel()

			edge, inside := newSearchProbe(probeIDs[0], "境目"), newSearchProbe(probeIDs[1], "範囲の中")
			outside := newSearchProbe(probeIDs[2], "範囲の外")
			edge.price, inside.price, outside.price = "19.995", "19.994", "19.996"
			f := domainproduct.SearchFilter{MaxPrice: mustPrice(t, "19.995")}
			assert.ElementsMatch(t, []string{"境目", "範囲の中"}, matchedNames(t, f, edge, inside, outside))
		})

		t.Run("廃番だけを指定すると、廃番の商品だけを返す", func(t *testing.T) {
			t.Parallel()

			hit, miss := newSearchProbe(probeIDs[0], "一致"), newSearchProbe(probeIDs[1], "不一致")
			hit.discontinuedAt = &searchBase
			f := domainproduct.SearchFilter{Discontinued: new(true)}
			assert.Equal(t, []string{"一致"}, matchedNames(t, f, hit, miss))
		})

		t.Run("廃番以外を指定すると、廃番の商品を除く", func(t *testing.T) {
			t.Parallel()

			hit, miss := newSearchProbe(probeIDs[0], "一致"), newSearchProbe(probeIDs[1], "不一致")
			miss.discontinuedAt = &searchBase
			f := domainproduct.SearchFilter{Discontinued: new(false)}
			assert.Equal(t, []string{"一致"}, matchedNames(t, f, hit, miss))
		})

		t.Run("キーワードは、大文字と小文字を分けず、名前と説明のどちらかに一致する", func(t *testing.T) {
			t.Parallel()

			byName, byDescription := newSearchProbe(probeIDs[0], "Dark Blue Pen"), newSearchProbe(probeIDs[1], "説明だけ")
			byDescription.description = new("a BLUE one")
			f := domainproduct.SearchFilter{Keyword: new("blue")}
			actual := matchedNames(t, f, byName, byDescription, newSearchProbe(probeIDs[2], "Red Pen"))
			assert.ElementsMatch(t, []string{"Dark Blue Pen", "説明だけ"}, actual)
		})

		t.Run("キーワードが空なら、説明がNULLの商品も返す", func(t *testing.T) {
			t.Parallel()

			described := newSearchProbe(probeIDs[1], "説明あり")
			described.description = new("説明")
			f := domainproduct.SearchFilter{Keyword: new("")}
			actual := matchedNames(t, f, newSearchProbe(probeIDs[0], "説明なし"), described)
			assert.ElementsMatch(t, []string{"説明なし", "説明あり"}, actual)
		})

		t.Run("キーワードの%は、任意の並びに一致する", func(t *testing.T) {
			t.Parallel()

			f := domainproduct.SearchFilter{Keyword: new("a%b")}
			actual := matchedNames(t, f, newSearchProbe(probeIDs[0], "axxb"), newSearchProbe(probeIDs[1], "ba"))
			assert.Equal(t, []string{"axxb"}, actual)
		})

		t.Run("キーワードの_は、任意の1文字に一致する", func(t *testing.T) {
			t.Parallel()

			f := domainproduct.SearchFilter{Keyword: new("a_b")}
			actual := matchedNames(t, f, newSearchProbe(probeIDs[0], "axb"), newSearchProbe(probeIDs[1], "axxb"))
			assert.Equal(t, []string{"axb"}, actual)
		})

		t.Run("キーワードの逆斜線は、次の文字を文字どおりに扱わせる", func(t *testing.T) {
			t.Parallel()

			f := domainproduct.SearchFilter{Keyword: new(`a\%b`)}
			actual := matchedNames(t, f, newSearchProbe(probeIDs[0], "a%b"), newSearchProbe(probeIDs[1], "axb"))
			assert.Equal(t, []string{"a%b"}, actual)
		})

		t.Run("キーワードとほかの条件の、両方に一致する商品だけを返す", func(t *testing.T) {
			t.Parallel()

			hit, byName := newSearchProbe(probeIDs[0], "pen"), newSearchProbe(probeIDs[1], "cheap pen")
			byDescription := newSearchProbe(probeIDs[2], "説明だけ")
			byDescription.description = new("pen")
			byName.price, byDescription.price = "10", "10"
			f := domainproduct.SearchFilter{Keyword: new("pen"), MinPrice: mustPrice(t, "1000")}
			assert.Equal(t, []string{"pen"}, matchedNames(t, f, hit, byName, byDescription))
		})
	})
}

func Test_categoryCodeConditions(t *testing.T) {
	t.Parallel()

	const unsortedCode, unsortedSortKey int16 = 32001, 32002

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, codes []int16) []int16 {
		t.Helper()
		var actual []int16
		txm.WithinTx(func(ctx context.Context) {
			q := query.Use(driver.Gorm(ctx, testDB))
			require.NoError(t, q.ProductCategory.WithContext(driver.WithQueryName(ctx, "product.test_insert_category")).
				Omit(q.ProductCategory.CreatedAt, q.ProductCategory.UpdatedAt).
				Create(&model.ProductCategory{
					ID: mustParse(t, probeIDs[0]), Code: unsortedCode, Name: "コードと表示順が違う", SortKey: unsortedSortKey,
				}))

			electronics := newSearchProbe(probeIDs[0], "電子機器の商品")
			books := newSearchProbe(probeIDs[1], "書籍の商品")
			books.categoryID = categoryBooks
			unsorted := newSearchProbe(probeIDs[2], "表示順がコードと異なる商品")
			unsorted.categoryID = probeIDs[0]
			insertSearchProbes(ctx, t, testDB, electronics, books, unsorted)

			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_category_codes")).
				Joins(q.Product.Category).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Where(categoryCodeConditions(q, ctx, codes)...).
				Find()
			require.NoError(t, err)
			actual = make([]int16, len(rows))
			for i, row := range rows {
				actual[i] = row.Category.Code
			}
		})
		return actual
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかのコードに一致するカテゴリを返す", func(t *testing.T) {
			t.Parallel()

			codes := []int16{categoryCodeElectronics, categoryCodeBooks}
			assert.ElementsMatch(t, codes, matched(t, codes))
		})

		t.Run("表示順ではなく、コードで絞り込む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int16{unsortedCode}, matched(t, []int16{unsortedCode}))
			assert.Empty(t, matched(t, []int16{unsortedSortKey}))
		})

		t.Run("知らないコードが混ざっていても、知っているコードには一致する", func(t *testing.T) {
			t.Parallel()

			actual := matched(t, []int16{maxCategoryCode, categoryCodeBooks})
			assert.Equal(t, []int16{categoryCodeBooks}, actual)
		})

		t.Run("空の一覧は、nilと同じく絞り込まない", func(t *testing.T) {
			t.Parallel()

			want := []int16{categoryCodeElectronics, categoryCodeBooks, unsortedCode}
			assert.ElementsMatch(t, want, matched(t, nil))
			assert.ElementsMatch(t, want, matched(t, []int16{}))
		})
	})
}

func Test_statusCodeConditions(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, codes []int16) []int16 {
		t.Helper()
		var actual []int16
		txm.WithinTx(func(ctx context.Context) {
			q := query.Use(driver.Gorm(ctx, testDB))
			inStock := newSearchProbe(probeIDs[0], "在庫のある商品")
			outOfStock := newSearchProbe(probeIDs[1], "在庫のない商品")
			outOfStock.statusID, outOfStock.quantity = statusOutOfStock, 0
			insertSearchProbes(ctx, t, testDB, inStock, outOfStock)

			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_status_codes")).
				Joins(q.Product.Status).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Where(statusCodeConditions(q, ctx, codes)...).
				Find()
			require.NoError(t, err)
			actual = make([]int16, len(rows))
			for i, row := range rows {
				actual[i] = row.Status.Code
			}
		})
		return actual
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかのコードに一致する状態を返す", func(t *testing.T) {
			t.Parallel()

			codes := []int16{statusCodeInStock, statusCodeOutOfStock}
			assert.ElementsMatch(t, codes, matched(t, codes))
		})

		t.Run("知らないコードが混ざっていても、知っているコードには一致する", func(t *testing.T) {
			t.Parallel()

			actual := matched(t, []int16{maxCategoryCode, statusCodeOutOfStock})
			assert.Equal(t, []int16{statusCodeOutOfStock}, actual)
		})

		t.Run("空の一覧は、nilと同じく絞り込まない", func(t *testing.T) {
			t.Parallel()

			want := []int16{statusCodeInStock, statusCodeOutOfStock}
			assert.ElementsMatch(t, want, matched(t, nil))
			assert.ElementsMatch(t, want, matched(t, []int16{}))
		})
	})
}

func Test_afterPublished(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, p searchPage, edits ...func([]searchProbe)) []string {
		t.Helper()
		var names []string
		txm.WithinTx(func(ctx context.Context) {
			probes := boundaryProbes()
			// 登録日時の前後を公開日時と逆にして、登録日時で比べる誤りを見つけられるようにします。
			probes[0].createdAt, probes[4].createdAt = probes[4].createdAt, probes[0].createdAt
			// 同じ日時の商品も、登録日時だけをずらします。
			probes[1].createdAt, probes[3].createdAt = probes[0].createdAt, probes[4].createdAt
			for _, edit := range edits {
				edit(probes)
			}
			insertSearchProbes(ctx, t, testDB, probes...)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_after_published")).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Where(afterPublished(q, p)...).
				Find()
			require.NoError(t, err)
			names = namesOf(rows)
		})
		return names
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		assertAfterContract(t, func(t *testing.T, p searchPage) []string {
			t.Helper()
			return matched(t, p)
		})

		t.Run("公開日の無い商品は、昇順でも降順でも返さない", func(t *testing.T) {
			t.Parallel()
			afterID := new(mustParse(t, probeIDs[2]))

			ascending := matched(t, searchPage{ascending: true, afterAt: &searchBase, afterID: afterID}, clearPublishedAt)
			descending := matched(t, searchPage{afterAt: &searchBase, afterID: afterID}, clearPublishedAt)

			assert.Empty(t, ascending)
			assert.Empty(t, descending)
		})
	})
}

func Test_afterCreated(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, p searchPage, edits ...func([]searchProbe)) []string {
		t.Helper()
		var names []string
		txm.WithinTx(func(ctx context.Context) {
			probes := boundaryProbes()
			// 公開日時の前後を登録日時と逆にして、公開日時で比べる誤りを見つけられるようにします。
			probes[0].publishedAt, probes[4].publishedAt = probes[4].publishedAt, probes[0].publishedAt
			// 同じ日時の商品も、公開日時だけをずらします。
			probes[1].publishedAt, probes[3].publishedAt = probes[0].publishedAt, probes[4].publishedAt
			for _, edit := range edits {
				edit(probes)
			}
			insertSearchProbes(ctx, t, testDB, probes...)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_after_created")).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Where(afterCreated(q, p)...).
				Find()
			require.NoError(t, err)
			names = namesOf(rows)
		})
		return names
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		assertAfterContract(t, func(t *testing.T, p searchPage) []string {
			t.Helper()
			return matched(t, p)
		})

		t.Run("公開日の無い商品も、登録日時とIDの境目で分けて返す", func(t *testing.T) {
			t.Parallel()
			afterID := new(mustParse(t, probeIDs[2]))

			ascending := matched(t, searchPage{ascending: true, afterAt: &searchBase, afterID: afterID}, clearPublishedAt)
			descending := matched(t, searchPage{afterAt: &searchBase, afterID: afterID}, clearPublishedAt)

			assert.ElementsMatch(t, []string{"同時刻の大", "後"}, ascending)
			assert.ElementsMatch(t, []string{"同時刻の小", "前"}, descending)
		})
	})
}

func Test_publishedOrder(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	ordered := func(t *testing.T, ascending bool) []string {
		t.Helper()
		var names []string
		txm.WithinTx(func(ctx context.Context) {
			probes := boundaryProbes()
			// 登録日時の前後を公開日時と逆にして、登録日時で並べる誤りを見つけられるようにします。
			probes[0].createdAt, probes[4].createdAt = probes[4].createdAt, probes[0].createdAt
			insertSearchProbes(ctx, t, testDB, probes...)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_published_order")).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Order(publishedOrder(q, ascending)...).
				Find()
			require.NoError(t, err)
			names = namesOf(rows)
		})
		return names
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("昇順では、公開日時が同じ商品をIDの昇順で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"前", "同時刻の小", "同時刻の中", "同時刻の大", "後"}, ordered(t, true))
		})

		t.Run("降順では、公開日時が同じ商品をIDの降順で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"後", "同時刻の大", "同時刻の中", "同時刻の小", "前"}, ordered(t, false))
		})
	})
}

func Test_createdOrder(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	ordered := func(t *testing.T, ascending bool) []string {
		t.Helper()
		var names []string
		txm.WithinTx(func(ctx context.Context) {
			probes := boundaryProbes()
			// 公開日時の前後を登録日時と逆にして、公開日時で並べる誤りを見つけられるようにします。
			probes[0].publishedAt, probes[4].publishedAt = probes[4].publishedAt, probes[0].publishedAt
			insertSearchProbes(ctx, t, testDB, probes...)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_created_order")).
				Where(q.Product.ID.In(allProbeIDs(t)...)).
				Order(createdOrder(q, ascending)...).
				Find()
			require.NoError(t, err)
			names = namesOf(rows)
		})
		return names
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("昇順では、登録日時が同じ商品をIDの昇順で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"前", "同時刻の小", "同時刻の中", "同時刻の大", "後"}, ordered(t, true))
		})

		t.Run("降順では、登録日時が同じ商品をIDの降順で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"後", "同時刻の大", "同時刻の中", "同時刻の小", "前"}, ordered(t, false))
		})
	})
}
