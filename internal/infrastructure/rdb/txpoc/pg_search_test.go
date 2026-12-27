package txpoc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	productrepo "go-boilerplate/internal/infrastructure/rdb/repository/product"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgsearch"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	searchCategoryID = 100
	searchStatusID   = 200
	searchMaxPages   = 10
	searchRuns       = 30
)

var (
	placeholder  = regexp.MustCompile(`\$\d+`)
	placeholders = regexp.MustCompile(`IN \(\?(,\?)*\)`)
)

type (
	searchProduct struct {
		ID              string  `json:"id"`
		Category        string  `json:"category"`
		Status          string  `json:"status"`
		Name            string  `json:"name"`
		Description     *string `json:"description"`
		Price           string  `json:"price"`
		Quantity        int32   `json:"quantity"`
		PublishedMinute *int    `json:"publishedMinute"`
		CreatedMinute   int     `json:"createdMinute"`
		Discontinued    bool    `json:"discontinued"`
	}

	searchFilter struct {
		CategoryID    *string `json:"categoryID"`
		StatusID      *string `json:"statusID"`
		CategoryCodes []int16 `json:"categoryCodes"`
		StatusCodes   []int16 `json:"statusCodes"`
		MinPrice      *string `json:"minPrice"`
		MaxPrice      *string `json:"maxPrice"`
		MinQuantity   *int32  `json:"minQuantity"`
		MaxQuantity   *int32  `json:"maxQuantity"`
		Discontinued  *bool   `json:"discontinued"`
		Keyword       *string `json:"keyword"`
	}

	searchExpectations struct {
		Check struct {
			ExistingSamples struct {
				Files int `json:"files"`
			} `json:"existingSamples"`
			Good   []string `json:"good"`
			Found  []string `json:"found"`
			Missed []struct {
				Function string `json:"function"`
			} `json:"missed"`
		} `json:"check"`
		Sharing struct {
			Conditions []string `json:"conditions"`
		} `json:"sharing"`
		SQL struct {
			Predicates map[string]json.RawMessage `json:"predicates"`
			Published  []string                   `json:"published"`
		} `json:"sql"`
		Plans struct {
			Rows  int      `json:"rows"`
			Modes []string `json:"modes"`
		} `json:"plans"`
		Results struct {
			PageSize   int              `json:"pageSize"`
			Categories map[string]int16 `json:"categories"`
			Statuses   map[string]int16 `json:"statuses"`
			Products   []searchProduct  `json:"products"`
			Cases      []struct {
				ID            string       `json:"id"`
				Filter        searchFilter `json:"filter"`
				AllDesc       []string     `json:"allDesc"`
				PublishedDesc []string     `json:"publishedDesc"`
			} `json:"cases"`
		} `json:"results"`
	}

	// searchRow は、今の一覧と試作の一覧の両方が返す項目です。
	searchRow struct {
		id, status, category    uuid.UUID
		name, price             string
		description             *string
		quantity, version       int
		threshold               *int
		created                 time.Time
		published, discontinued *time.Time
	}

	sentStatement struct {
		sql  string
		args []any
	}

	// searchEngine は、同じ検索を、今の SQL か GORM のどちらかで行い、最初に送った文も返します。
	searchEngine struct {
		list  func(ctx context.Context, f pgsearch.Filter, p pgsearch.Page) ([]searchRow, sentStatement, error)
		count func(ctx context.Context, f pgsearch.Filter) (int64, sentStatement, error)
	}

	// sentDB は、最初に送った文を覚えます。
	sentDB struct {
		driver.DatabaseDriver

		first sentStatement
	}
)

// planCounts は、準備した文を実行した回数を、計画の種類ごとに分けたものです。
type planCounts struct{ generic, custom int64 }

type searchTiming struct {
	name string
	sent sentStatement
	took []time.Duration
}

func countPlans(ctx context.Context, t *testing.T, tx pgx.Tx, name string) planCounts {
	t.Helper()
	var c planCounts
	require.NoError(t, tx.QueryRow(ctx, "SELECT generic_plans, custom_plans FROM pg_prepared_statements WHERE name = $1", name).
		Scan(&c.generic, &c.custom))
	return c
}

func (s *sentDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	s.keep(sql, args)
	return s.DatabaseDriver.Query(ctx, sql, args...)
}

func (s *sentDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	s.keep(sql, args)
	return s.DatabaseDriver.QueryRow(ctx, sql, args...)
}

func (s *sentDB) keep(sql string, args []any) {
	if s.first.sql == "" {
		s.first = sentStatement{sql: sql, args: slices.Clone(args)}
	}
}

func loadSearch(t *testing.T) searchExpectations {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile("testdata/pg_search_expectations.json")
	require.NoError(t, err)
	var out searchExpectations
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

func newSearchEnv(t *testing.T) *pgEnv {
	t.Helper()
	return newPgEnv(t, pgEnvOptions{tables: []string{"products", "product_statuses", "product_categories", "product_images"}})
}

func searchPrice(t *testing.T, s string) money.Price {
	t.Helper()
	d, err := decimal.Parse(s)
	require.NoError(t, err)
	p, err := money.NewPrice(d)
	require.NoError(t, err)
	return p
}

func searchTime(minute int) time.Time { return time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC) }

func (x searchExpectations) filter(t *testing.T, f searchFilter, published bool) pgsearch.Filter {
	t.Helper()
	price := func(s string) money.Price { return searchPrice(t, s) }
	return pgsearch.Filter{Published: published, SearchFilter: product.SearchFilter{
		CategoryID: ptr.Map(f.CategoryID, func(s string) uuid.UUID { return fixedID(t, searchCategoryID+int(x.Results.Categories[s])) }),
		StatusID:   ptr.Map(f.StatusID, func(s string) uuid.UUID { return fixedID(t, searchStatusID+int(x.Results.Statuses[s])) }),
		MinPrice:   ptr.Map(f.MinPrice, price), MaxPrice: ptr.Map(f.MaxPrice, price),
		CategoryCodes: f.CategoryCodes, StatusCodes: f.StatusCodes, MinQuantity: f.MinQuantity, MaxQuantity: f.MaxQuantity,
		Discontinued: f.Discontinued, Keyword: f.Keyword,
	}}
}

// where は、f を指定した検索の WHERE と、渡す値の並びを、期待値から組み立てます。
func (x searchExpectations) where(t *testing.T, f pgsearch.Filter) (string, []any) {
	t.Helper()
	values := map[string][]any{}
	add := func(name string, set bool, vs ...any) {
		if set {
			values[name] = vs
		}
	}
	add("categoryID", f.CategoryID != nil, orZero(f.CategoryID))
	add("statusID", f.StatusID != nil, orZero(f.StatusID))
	add("categoryCodes", len(f.CategoryCodes) > 0, anySlice(f.CategoryCodes)...)
	add("statusCodes", len(f.StatusCodes) > 0, anySlice(f.StatusCodes)...)
	add("minPrice", f.MinPrice != nil, orZero(f.MinPrice).Decimal())
	add("maxPrice", f.MaxPrice != nil, orZero(f.MaxPrice).Decimal())
	add("minQuantity", f.MinQuantity != nil, orZero(f.MinQuantity))
	add("maxQuantity", f.MaxQuantity != nil, orZero(f.MaxQuantity))
	add("discontinued", f.Discontinued != nil)
	keyword := "%" + orZero(f.Keyword) + "%"
	add("keyword", f.Keyword != nil, keyword, keyword)

	var parts []string
	binds := []any{}
	if f.Published {
		parts = slices.Clone(x.SQL.Published)
	}
	for _, name := range x.Sharing.Conditions {
		vs, ok := values[name]
		if !ok {
			continue
		}
		raw := x.SQL.Predicates[name]
		if name == "discontinued" {
			var either map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &either))
			raw = either[fmt.Sprint(*f.Discontinued)]
		}
		var predicates []string
		require.NoError(t, json.Unmarshal(raw, &predicates), name)
		parts = append(parts, predicates...)
		binds = append(binds, vs...)
	}
	return strings.Join(parts, " AND "), binds
}

func orZero[T any](p *T) T {
	var zero T
	return ptr.Deref(p, zero)
}

func anySlice[T any](vs []T) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out
}

// condition は、送った文の WHERE を、引用符と番号を除いた形で返します。
func (s sentStatement) condition() string {
	text := placeholder.ReplaceAllString(strings.ReplaceAll(s.sql, `"`, ""), "?")
	text, _, _ = strings.Cut(placeholders.ReplaceAllString(text, "IN (?...)"), " ORDER BY ")
	_, text, _ = strings.Cut(text, " WHERE ")
	return text
}

// bound は、渡した値を返します。文の中の番号は、1 から順に、値の数だけ並んでいなければなりません。
func (s sentStatement) bound(t *testing.T) []any {
	t.Helper()
	numbers := make([]string, len(s.args))
	for i := range s.args {
		numbers[i] = fmt.Sprintf("$%d", i+1)
	}
	assert.Equal(t, strings.Join(numbers, " "), strings.Join(placeholder.FindAllString(s.sql, -1), " "))
	return append([]any{}, s.args...)
}

func (e *pgEnv) seedSearch(ctx context.Context, t *testing.T, x searchExpectations) {
	t.Helper()
	for name, code := range x.Results.Categories {
		e.seedSQL(ctx, t, `INSERT INTO {product_categories} (id, name, code, sort_key) VALUES ($1, $2, $3, $3)`,
			fixedID(t, searchCategoryID+int(code)), name, code)
	}
	for name, code := range x.Results.Statuses {
		e.seedSQL(ctx, t, `INSERT INTO {product_statuses} (id, name, code, sort_key) VALUES ($1, $2, $3, $3)`,
			fixedID(t, searchStatusID+int(code)), name, code)
	}
	for i, p := range x.Results.Products {
		created := searchTime(p.CreatedMinute)
		var discontinued *time.Time
		if p.Discontinued {
			discontinued = &created
		}
		e.seedSQL(ctx, t, `INSERT INTO {products} (id, name, description, price, quantity, status_id, category_id,
published_at, discontinued_at, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			fixedID(t, i+1), p.Name, p.Description, searchPrice(t, p.Price).Decimal(), p.Quantity,
			fixedID(t, searchStatusID+int(x.Results.Statuses[p.Status])), fixedID(t, searchCategoryID+int(x.Results.Categories[p.Category])),
			ptr.Map(p.PublishedMinute, searchTime), discontinued, created)
	}
}

func (e *pgEnv) currentSearch(t *testing.T) searchEngine {
	t.Helper()
	open := func() (*sentDB, product.Repository) {
		db := &sentDB{DatabaseDriver: e.measured}
		return db, productrepo.New(db, observability.NewNoopTracerFactory(t))
	}
	return searchEngine{
		list: func(ctx context.Context, f pgsearch.Filter, p pgsearch.Page) ([]searchRow, sentStatement, error) {
			db, repo := open()
			limit := int32(p.Limit) //nolint:gosec // 試験が渡す 1 ページの件数
			var rows product.Products
			var err error
			if f.Published {
				rows, err = repo.FindPublishedList(ctx, product.ListParams{
					SearchFilter: f.SearchFilter, Limit: limit, Ascending: p.Ascending, AfterPublishedAt: p.AfterAt, AfterID: p.AfterID,
				})
			} else {
				rows, err = repo.FindAllList(ctx, product.AllListParams{
					SearchFilter: f.SearchFilter, Limit: limit, Ascending: p.Ascending, AfterCreatedAt: p.AfterAt, AfterID: p.AfterID,
				})
			}
			out := make([]searchRow, 0, len(rows))
			for _, r := range rows {
				out = append(out, searchRow{
					id: r.ID(), status: r.Status().ID(), category: r.Category().ID(), name: r.Name(), description: r.Description(),
					price: r.Price().Decimal().String(), quantity: r.Quantity(), threshold: r.StockWarningThreshold(), version: r.Version(),
					created: r.CreatedAt().UTC(), published: ptr.Map(r.PublishedAt(), time.Time.UTC),
					discontinued: ptr.Map(r.DiscontinuedAt(), time.Time.UTC),
				})
			}
			return out, db.first, err
		},
		count: func(ctx context.Context, f pgsearch.Filter) (int64, sentStatement, error) {
			db, repo := open()
			count := repo.CountAll
			if f.Published {
				count = repo.CountPublished
			}
			n, err := count(ctx, f.SearchFilter)
			return n, db.first, err
		},
	}
}

func modelRow(r *model.Product) searchRow {
	toInt := func(v int32) int { return int(v) }
	return searchRow{
		id: r.ID, status: r.StatusID, category: r.CategoryID, name: r.Name, description: r.Description, price: r.Price.String(),
		quantity: int(r.Quantity), threshold: ptr.Map(r.StockWarningThreshold, toInt), version: int(r.LockVersion),
		created: r.CreatedAt.UTC(), published: ptr.Map(r.PublishedAt, time.Time.UTC), discontinued: ptr.Map(r.DiscontinuedAt, time.Time.UTC),
	}
}

func (e *pgEnv) gormSearch(t *testing.T) searchEngine {
	t.Helper()
	open := func(ctx context.Context) (*sentStatement, *gorm.DB) {
		var sent sentStatement
		db := e.gorm(ctx, t)
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:sent", func(d *gorm.DB) {
			sent = sentStatement{sql: d.Statement.SQL.String(), args: slices.Clone(d.Statement.Vars)}
		}))
		return &sent, db
	}
	return searchEngine{
		list: func(ctx context.Context, f pgsearch.Filter, p pgsearch.Page) ([]searchRow, sentStatement, error) {
			sent, db := open(ctx)
			rows, err := pgsearch.List(ctx, db, f, p)
			out := make([]searchRow, 0, len(rows))
			for _, r := range rows {
				out = append(out, modelRow(r))
			}
			return out, *sent, err
		},
		count: func(ctx context.Context, f pgsearch.Filter) (int64, sentStatement, error) {
			sent, db := open(ctx)
			n, err := pgsearch.Count(ctx, db, f)
			return n, *sent, err
		},
	}
}

// walk は、一覧を最後のページまでたどり、返った順の行を返します。
func (s searchEngine) walk(ctx context.Context, t *testing.T, f pgsearch.Filter, ascending bool, size int) []searchRow {
	t.Helper()
	page := pgsearch.Page{Ascending: ascending, Limit: size}
	var out []searchRow
	for range searchMaxPages {
		rows, _, err := s.list(ctx, f, page)
		require.NoError(t, err)
		require.LessOrEqual(t, len(rows), size)
		out = append(out, rows...)
		if len(rows) < size {
			return out
		}
		last := rows[len(rows)-1]
		page.AfterAt, page.AfterID = &last.created, &last.id
		if f.Published {
			page.AfterAt = last.published
		}
	}
	require.Fail(t, "一覧が終わらない")
	return nil
}

// observeSearch は、全部の条件・母集団・向きの一覧の ID と、件数を返します。
func (x searchExpectations) observeSearch(ctx context.Context, t *testing.T, s searchEngine) (map[string][]string, map[string][]searchRow) {
	t.Helper()
	names := map[uuid.UUID]string{}
	for i, p := range x.Results.Products {
		names[fixedID(t, i+1)] = p.ID
	}
	ids, rows := map[string][]string{}, map[string][]searchRow{}
	for _, c := range x.Results.Cases {
		for _, published := range []bool{false, true} {
			f := x.filter(t, c.Filter, published)
			n, _, err := s.count(ctx, f)
			require.NoError(t, err)
			ids[searchKey(c.ID, published, "count")] = []string{fmt.Sprint(n)}
			for _, ascending := range []bool{false, true} {
				key := searchKey(c.ID, published, fmt.Sprintf("ascending=%t", ascending))
				rows[key] = s.walk(ctx, t, f, ascending, x.Results.PageSize)
				ids[key] = []string{}
				for _, r := range rows[key] {
					ids[key] = append(ids[key], names[r.id])
				}
			}
		}
	}
	return ids, rows
}

func searchKey(id string, published bool, what string) string {
	return fmt.Sprintf("%s published=%t %s", id, published, what)
}

func (x searchExpectations) wantedSearch() map[string][]string {
	out := map[string][]string{}
	for _, c := range x.Results.Cases {
		for published, desc := range map[bool][]string{false: c.AllDesc, true: c.PublishedDesc} {
			asc := slices.Clone(desc)
			slices.Reverse(asc)
			out[searchKey(c.ID, published, "count")] = []string{fmt.Sprint(len(desc))}
			out[searchKey(c.ID, published, "ascending=false")] = desc
			out[searchKey(c.ID, published, "ascending=true")] = asc
		}
	}
	return out
}

func TestPgPoCSearchResults(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部の条件・母集団・向きで、今の SQL も GORM も、決めた商品を決めた順に返す", func(t *testing.T) {
			t.Parallel()
			x, e, ctx := loadSearch(t), newSearchEnv(t), t.Context()
			e.seedSearch(ctx, t, x)
			want := x.wantedSearch()
			current, currentRows := x.observeSearch(ctx, t, e.currentSearch(t))
			assert.Equal(t, want, current)
			trial, trialRows := x.observeSearch(ctx, t, e.gormSearch(t))
			assert.Equal(t, want, trial)
			assert.Equal(t, currentRows, trialRows)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査が見落とす、分岐の中での条件の足し忘れは、結果の違いで分かる", func(t *testing.T) {
			t.Parallel()
			x, e, ctx := loadSearch(t), newSearchEnv(t), t.Context()
			e.seedSearch(ctx, t, x)
			s := e.gormSearch(t)
			count := s.count
			s.count = func(ctx context.Context, f pgsearch.Filter) (int64, sentStatement, error) {
				if f.MinQuantity != nil {
					f.MaxQuantity = nil
				}
				return count(ctx, f)
			}
			got, _ := x.observeSearch(ctx, t, s)
			assert.NotEqual(t, x.wantedSearch(), got)
		})
	})
}

func TestPgPoCSearchSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した条件だけを SQL に書き、値は全部 bind で渡す", func(t *testing.T) {
			t.Parallel()
			x, e, ctx := loadSearch(t), newSearchEnv(t), t.Context()
			s := e.gormSearch(t)
			for _, c := range x.Results.Cases {
				for _, published := range []bool{false, true} {
					f := x.filter(t, c.Filter, published)
					where, binds := x.where(t, f)
					_, counted, err := s.count(ctx, f)
					require.NoError(t, err)
					assert.Equal(t, where, counted.condition(), c.ID)
					assert.Equal(t, binds, counted.bound(t), c.ID)
					_, listed, err := s.list(ctx, f, pgsearch.Page{Limit: x.Results.PageSize})
					require.NoError(t, err)
					assert.Equal(t, where, listed.condition(), c.ID)
					assert.Equal(t, append(binds, x.Results.PageSize), listed.bound(t), c.ID)
				}
			}
		})

		t.Run("一覧も件数も 1 つの文で送り、通信に出る bind の数も同じになる", func(t *testing.T) {
			t.Parallel()
			e := newSearchEnv(t)
			f := pgsearch.Filter{SearchFilter: product.SearchFilter{Keyword: new("apple")}}
			window := e.measure(t, func(ctx context.Context, db *gorm.DB) {
				_, err := pgsearch.List(ctx, db, f, pgsearch.Page{Limit: 1})
				require.NoError(t, err)
			})
			assert.Equal(t, []int{3}, window.Binds())
			window = e.measure(t, func(ctx context.Context, db *gorm.DB) {
				_, err := pgsearch.Count(ctx, db, f)
				require.NoError(t, err)
			})
			assert.Equal(t, []int{2}, window.Binds())
		})
	})
}

// trigramIndexes は、写した表の検索用の索引の名前を返します。
func (e *pgEnv) trigramIndexes(ctx context.Context, t *testing.T) []string {
	t.Helper()
	rows, err := e.admin.Query(ctx, `SELECT indexname::text FROM pg_indexes
WHERE schemaname = $1 AND tablename = 'products' AND indexdef LIKE '%gin_trgm_ops%'`, e.schema)
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.Len(t, names, 2)
	return names
}

// explain は、settings を SET LOCAL した tx で、sent の計画を返します。
func (e *pgEnv) explain(ctx context.Context, t *testing.T, sent sentStatement, settings ...string) string {
	t.Helper()
	tx, err := e.measured.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	for _, s := range settings {
		_, err = tx.Exec(ctx, "SET LOCAL "+s)
		require.NoError(t, err)
	}
	// 準備した文は、tx を戻しても接続に残る。
	defer func() { _ = tx.Conn().Deallocate(ctx, "explained") }()
	return explainPrepared(ctx, t, tx, "explained", sent)
}

func explainPrepared(ctx context.Context, t *testing.T, tx pgx.Tx, name string, sent sentStatement) string {
	t.Helper()
	_, err := tx.Conn().Prepare(ctx, name, sent.sql)
	require.NoError(t, err)
	args := make([]string, len(sent.args))
	for i, a := range sent.args {
		args[i] = literal(t, a)
	}
	call := name
	if len(args) > 0 {
		call += "(" + strings.Join(args, ", ") + ")"
	}
	var plan string
	require.NoError(t, tx.QueryRow(ctx, "EXPLAIN (FORMAT JSON) EXECUTE "+call, pgx.QueryExecModeSimpleProtocol).Scan(&plan))
	return plan
}

// literal は、文字列・整数・NULL だけを SQL の値に書きます。計画を調べる検索は、ほかの型の値を渡しません。
func literal(t *testing.T, v any) string {
	t.Helper()
	text := fmt.Sprint(v)
	switch v := v.(type) {
	case string:
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	case *string:
		if v != nil {
			return literal(t, *v)
		}
	case []int16:
		require.Nil(t, v)
		return "NULL"
	case int, int32:
		return text
	}
	require.Equal(t, "<nil>", text)
	return "NULL"
}

// used は、計画に出た indexes の名前を返します。
func used(plan string, indexes []string) []string {
	return slices.DeleteFunc(slices.Clone(indexes), func(name string) bool { return !strings.Contains(plan, `"`+name+`"`) })
}

func TestPgPoCSearchIndexUsable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーワードだけの件数は、今の SQL も GORM も検索用の索引を使える形になり、一覧の計画は、検索用の索引を使うかどうかが同じになる", func(t *testing.T) {
			t.Parallel()
			x, e, ctx := loadSearch(t), newSearchEnv(t), t.Context()
			e.seedSearch(ctx, t, x)
			indexes := e.trigramIndexes(ctx, t)
			f := pgsearch.Filter{SearchFilter: product.SearchFilter{Keyword: new("apple")}}
			fixed := map[string][]string{}
			for name, s := range map[string]searchEngine{"sqlc": e.currentSearch(t), "gorm": e.gormSearch(t)} {
				_, counted, err := s.count(ctx, f)
				require.NoError(t, err)
				assert.Equal(t, indexes, used(e.explain(ctx, t, counted, "enable_seqscan = off"), indexes), name)
				_, listed, err := s.list(ctx, f, pgsearch.Page{Limit: x.Results.PageSize})
				require.NoError(t, err)
				fixed[name] = used(e.explain(ctx, t, listed, "enable_seqscan = off"), indexes)
				// 並び順の索引が先に選ばれると、検索用の索引を使える形かどうかは分からない。合否にせず、それも止めた結果を記録に出す。
				t.Logf("search-index list of %s, enable_indexscan off too: trigram=%v", name,
					used(e.explain(ctx, t, listed, "enable_seqscan = off", "enable_indexscan = off"), indexes))
			}
			assert.Equal(t, fixed["sqlc"], fixed["gorm"])
			t.Logf("search-index list, only enable_seqscan off: trigram=%v", fixed)
		})
	})
}

// seedManyProducts は、n 件の商品を入れます。千件に 1 件だけ、名前に needle を含みます。
func (e *pgEnv) seedManyProducts(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {product_statuses} (id, name, code, sort_key)
SELECT id(200 + i), 's' || i, i, i FROM generate_series(1, 3) AS i`)
	e.seedSQL(ctx, t, `INSERT INTO {product_categories} (id, name, code, sort_key)
SELECT id(100 + i), 'c' || i, i, i FROM generate_series(1, 10) AS i`)
	e.seedSQL(ctx, t, `INSERT INTO {products} (id, name, description, price, quantity, status_id, category_id, published_at, created_at)
SELECT id(1000 + i), md5(i::text) || CASE WHEN i % 1000 = 0 THEN ' needle' ELSE '' END, md5((-i)::text), i % 5000, i % 100,
id(201 + i % 3), id(101 + i % 10), CASE WHEN i % 5 > 0 THEN timestamptz '2026-01-01' + i * interval '1 second' END,
timestamptz '2026-01-01' + i * interval '1 second' FROM generate_series(1, $1::int) AS i`, n)
	e.seedSQL(ctx, t, "ANALYZE {products}")
}

// timeSearch は、同じ接続で、準備した文を順番を入れ替えながら searchRuns 回ずつ実行し、計画と時間を記録に出します。
func (e *pgEnv) timeSearch(ctx context.Context, t *testing.T, query, mode string, indexes []string, timings []*searchTiming) {
	t.Helper()
	tx, err := e.measured.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SET LOCAL plan_cache_mode = "+mode)
	require.NoError(t, err)
	defer func() {
		for _, x := range timings {
			_ = tx.Conn().Deallocate(ctx, x.name)
		}
	}()
	plans, medians := map[string]string{}, map[string]time.Duration{}
	for _, x := range timings {
		plans[x.name] = explainPrepared(ctx, t, tx, x.name, x.sent)
	}
	planned := map[string]planCounts{}
	for _, x := range timings {
		planned[x.name] = countPlans(ctx, t, tx, x.name)
	}
	for range searchRuns {
		for _, x := range timings {
			start := time.Now()
			_, err := tx.Exec(ctx, x.name, x.sent.args...)
			x.took = append(x.took, time.Since(start))
			require.NoError(t, err)
		}
		slices.Reverse(timings)
	}
	want := planCounts{custom: searchRuns}
	if mode == "force_generic_plan" {
		want = planCounts{generic: searchRuns}
	}
	for _, x := range timings {
		total := countPlans(ctx, t, tx, x.name)
		ran := planCounts{generic: total.generic - planned[x.name].generic, custom: total.custom - planned[x.name].custom}
		// 頼んだ種類でない計画の時間を、その種類の結果として残さない。
		if !assert.Equal(t, want, ran, "%s %s %s", query, mode, x.name) {
			continue
		}
		slices.Sort(x.took)
		medians[x.name] = (x.took[searchRuns/2-1] + x.took[searchRuns/2]) / 2
		t.Logf("search-plan query=%s mode=%s engine=%s trigram=%v median=%s min=%s max=%s generic=%d custom=%d nodes=%v", query, mode, x.name,
			used(plans[x.name], indexes), medians[x.name], x.took[0], x.took[searchRuns-1], ran.generic, ran.custom, planNodes(t, plans[x.name]))
	}
	if len(medians) == len(timings) {
		t.Logf("search-plan query=%s mode=%s gorm/sqlc=%.2f", query, mode, float64(medians["gorm"])/float64(medians["sqlc"]))
	}
}

// planNodes は、計画の節の種類、索引の名前、索引の条件を、外側から順に返します。
func planNodes(t *testing.T, plan string) []string {
	t.Helper()
	type node struct {
		Type  string            `json:"Node Type"`  //nolint:tagliatelle // EXPLAIN の項目名
		Index string            `json:"Index Name"` //nolint:tagliatelle // EXPLAIN の項目名
		Cond  string            `json:"Index Cond"` //nolint:tagliatelle // EXPLAIN の項目名
		Plans []json.RawMessage `json:"Plans"`      //nolint:tagliatelle // EXPLAIN の項目名
	}
	var roots []struct {
		Plan json.RawMessage `json:"Plan"` //nolint:tagliatelle // EXPLAIN の項目名
	}
	require.NoError(t, json.Unmarshal([]byte(plan), &roots))
	require.Len(t, roots, 1)
	var out []string
	for rest := []json.RawMessage{roots[0].Plan}; len(rest) > 0; {
		var n node
		require.NoError(t, json.Unmarshal(rest[0], &n))
		out = append(out, strings.TrimRight(n.Type+" "+n.Index+" "+n.Cond, " "))
		rest = slices.Concat(n.Plans, rest[1:])
	}
	return out
}

//nolint:paralleltest // 5 万行の投入と計測が、時間の上限を見るほかの試験と重ならないようにする
func TestPgPoCSearchPlans(t *testing.T) {
	if *pgEvidenceDir == "" {
		t.Skip("計画と時間を記録する場所が、この実行には渡されていない")
	}
	t.Run("正常系", func(t *testing.T) {
		t.Run("5 万行で選ばれた計画と時間を、今の SQL と GORM で並べて記録に出す", func(t *testing.T) {
			x, e, ctx := loadSearch(t), newSearchEnv(t), t.Context()
			e.seedManyProducts(ctx, t, x.Plans.Rows)
			indexes := e.trigramIndexes(ctx, t)
			engines := map[string]searchEngine{"sqlc": e.currentSearch(t), "gorm": e.gormSearch(t)}
			names := slices.Sorted(maps.Keys(engines))
			keyword := pgsearch.Filter{SearchFilter: product.SearchFilter{Keyword: new("needle")}}
			for _, mode := range x.Plans.Modes {
				var none, selective []*searchTiming
				for _, name := range names {
					_, listed, err := engines[name].list(ctx, pgsearch.Filter{Published: true}, pgsearch.Page{Limit: x.Results.PageSize})
					require.NoError(t, err)
					none = append(none, &searchTiming{name: name, sent: listed})
					n, counted, err := engines[name].count(ctx, keyword)
					require.NoError(t, err)
					require.Equal(t, int64(x.Plans.Rows/1000), n)
					selective = append(selective, &searchTiming{name: name, sent: counted})
				}
				e.timeSearch(ctx, t, "none-list", mode, indexes, none)
				e.timeSearch(ctx, t, "keyword-selective-count", mode, indexes, selective)
			}
		})
	})
}
