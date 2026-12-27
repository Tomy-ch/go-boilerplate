package pgsearch_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgsearch"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type statement struct {
	head, where, order string
	vars               []any
}

// openDry は、SQL を組み立てるだけで実行しない *gorm.DB を開き、組み立てるたびに use へ渡します。
func openDry(t *testing.T, use func(*gorm.DB)) *gorm.DB {
	t.Helper()
	cfg := txpoc.GormConfig()
	cfg.DryRun = true
	db, err := txpoc.OpenGorm(&sql.Tx{}, cfg)
	require.NoError(t, err)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:use", use))
	return db
}

func build(t *testing.T, run func(context.Context, *gorm.DB) error) statement {
	t.Helper()
	var out statement
	var calls int
	db := openDry(t, func(d *gorm.DB) {
		calls++
		text := strings.ReplaceAll(d.Statement.SQL.String(), `"`, "")
		text, out.order, _ = strings.Cut(text, " ORDER BY ")
		text, out.where, _ = strings.Cut(text, " WHERE ")
		out.head, _, _ = strings.Cut(text, " FROM ")
		out.vars = slices.Clone(d.Statement.Vars)
	})
	require.NoError(t, run(t.Context(), db))
	require.Equal(t, 1, calls)
	return out
}

func buildCount(t *testing.T, f pgsearch.Filter) statement {
	t.Helper()
	return build(t, func(ctx context.Context, db *gorm.DB) error {
		_, err := pgsearch.Count(ctx, db, f)
		return err
	})
}

func buildList(t *testing.T, f pgsearch.Filter, p pgsearch.Page) statement {
	t.Helper()
	return build(t, func(ctx context.Context, db *gorm.DB) error {
		_, err := pgsearch.List(ctx, db, f, p)
		return err
	})
}

func parsePrice(t *testing.T, s string) *money.Price {
	t.Helper()
	d, err := decimal.Parse(s)
	require.NoError(t, err)
	p, err := money.NewPrice(d)
	require.NoError(t, err)
	return &p
}

func newID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

func TestList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数の上限を値として渡す", func(t *testing.T) {
			t.Parallel()
			got := buildList(t, pgsearch.Filter{}, pgsearch.Page{Limit: 7})
			assert.Empty(t, got.where)
			assert.Equal(t, "products.created_at DESC,products.id DESC LIMIT $1", got.order)
			assert.Equal(t, []any{7}, got.vars)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせの失敗を、原因を含めて返す", func(t *testing.T) {
			t.Parallel()
			errQuery := xerrors.New("query")
			_, err := pgsearch.List(
				t.Context(),
				openDry(t, func(d *gorm.DB) { _ = d.AddError(errQuery) }),
				pgsearch.Filter{},
				pgsearch.Page{Limit: 1},
			)
			require.ErrorIs(t, err, errQuery)
		})
	})
}

func TestCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件が無ければ、全件を数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, statement{head: "SELECT count(*)"}, buildCount(t, pgsearch.Filter{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせの失敗を、原因を含めて返す", func(t *testing.T) {
			t.Parallel()
			errQuery := xerrors.New("query")
			_, err := pgsearch.Count(t.Context(), openDry(t, func(d *gorm.DB) { _ = d.AddError(errQuery) }), pgsearch.Filter{})
			require.ErrorIs(t, err, errQuery)
		})
	})
}

func Test_conditions(t *testing.T) {
	t.Parallel()

	filtered := func(f product.SearchFilter, where string, vars ...any) func(*testing.T) {
		return func(t *testing.T) {
			t.Parallel()
			got := buildCount(t, pgsearch.Filter{SearchFilter: f})
			assert.Equal(t, where, got.where)
			assert.Equal(t, vars, got.vars)
		}
	}
	id, price := newID(t), parsePrice(t, "300.00")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開済みだけに絞る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "products.published_at IS NOT NULL", buildCount(t, pgsearch.Filter{Published: true}).where)
		})
		t.Run("カテゴリの ID", filtered(product.SearchFilter{CategoryID: &id}, "products.category_id = $1", id))
		t.Run("ステータスの ID", filtered(product.SearchFilter{StatusID: &id}, "products.status_id = $1", id))
		t.Run("カテゴリのコード", filtered(product.SearchFilter{CategoryCodes: []int16{1, 2}},
			"product_categories.code IN ($1,$2)", int16(1), int16(2)))
		t.Run("ステータスのコード", filtered(product.SearchFilter{StatusCodes: []int16{1, 2}},
			"product_statuses.code IN ($1,$2)", int16(1), int16(2)))
		t.Run("コードが 1 つなら、GORM は等号で書く", filtered(product.SearchFilter{StatusCodes: []int16{3}},
			"product_statuses.code = $1", int16(3)))
		t.Run("空のコードの並びは、絞り込まない", filtered(product.SearchFilter{CategoryCodes: []int16{}, StatusCodes: []int16{}}, ""))
		t.Run("価格の下限", filtered(product.SearchFilter{MinPrice: price}, "products.price >= $1", price.Decimal()))
		t.Run("価格の上限", filtered(product.SearchFilter{MaxPrice: price}, "products.price <= $1", price.Decimal()))
		t.Run("在庫の下限は、0 でも絞り込む", filtered(product.SearchFilter{MinQuantity: new(int32)}, "products.quantity >= $1", int32(0)))
		t.Run("在庫の上限は、0 でも絞り込む", filtered(product.SearchFilter{MaxQuantity: new(int32)}, "products.quantity <= $1", int32(0)))
		t.Run("廃番だけ", filtered(product.SearchFilter{Discontinued: new(true)}, "products.discontinued_at IS NOT NULL"))
		t.Run("廃番でないものだけ", filtered(product.SearchFilter{Discontinued: new(false)}, "products.discontinued_at IS NULL"))
		t.Run("キーワードは、名前か説明のどちらかに含めばよい", filtered(product.SearchFilter{Keyword: new("a%b")},
			"(products.name ILIKE $1 OR products.description ILIKE $2)", "%a%b%", "%a%b%"))
		t.Run("ほかの条件とは、かつでつなぐ", filtered(product.SearchFilter{MinQuantity: new(int32), Keyword: new("a")},
			"products.quantity >= $1 AND (products.name ILIKE $2 OR products.description ILIKE $3)", int32(0), "%a%", "%a%"))
	})
}

func Test_pattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後に % を付け、中の % と _ は変えない", func(t *testing.T) {
			t.Parallel()
			got := buildCount(t, pgsearch.Filter{SearchFilter: product.SearchFilter{Keyword: new("a%b_c")}})
			assert.Equal(t, []any{"%a%b_c%", "%a%b_c%"}, got.vars)
		})
	})
}

func Test_after(t *testing.T) {
	t.Parallel()

	at, id := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), newID(t)
	following := func(published, ascending bool, where string) func(*testing.T) {
		return func(t *testing.T) {
			t.Parallel()
			got := buildList(t, pgsearch.Filter{Published: published}, pgsearch.Page{Ascending: ascending, AfterAt: &at, AfterID: &id, Limit: 1})
			assert.Equal(t, where, got.where)
			assert.Equal(t, []any{at, at, id, 1}, got.vars)
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開日時の昇順", following(true, true, "products.published_at IS NOT NULL AND "+
			"(products.published_at > $1 OR (products.published_at = $2 AND products.id > $3))"))
		t.Run("公開日時の降順", following(true, false, "products.published_at IS NOT NULL AND "+
			"(products.published_at < $1 OR (products.published_at = $2 AND products.id < $3))"))
		t.Run("登録日時の昇順", following(false, true,
			"(products.created_at > $1 OR (products.created_at = $2 AND products.id > $3))"))
		t.Run("登録日時の降順", following(false, false,
			"(products.created_at < $1 OR (products.created_at = $2 AND products.id < $3))"))

		t.Run("日時と ID の片方だけなら、先頭から返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, buildList(t, pgsearch.Filter{}, pgsearch.Page{AfterAt: &at, Limit: 1}).where)
			assert.Empty(t, buildList(t, pgsearch.Filter{}, pgsearch.Page{AfterID: &id, Limit: 1}).where)
		})
	})
}

func Test_order(t *testing.T) {
	t.Parallel()

	ordered := func(published, ascending bool, want string) func(*testing.T) {
		return func(t *testing.T) {
			t.Parallel()
			got := buildList(t, pgsearch.Filter{Published: published}, pgsearch.Page{Ascending: ascending, Limit: 1})
			assert.Equal(t, want+" LIMIT $1", got.order)
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開日時の昇順", ordered(true, true, "products.published_at,products.id"))
		t.Run("公開日時の降順", ordered(true, false, "products.published_at DESC,products.id DESC"))
		t.Run("登録日時の昇順", ordered(false, true, "products.created_at,products.id"))
		t.Run("登録日時の降順", ordered(false, false, "products.created_at DESC,products.id DESC"))
	})
}
