package txpoc_test

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/decimal"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	formRaw    = "raw"
	formGenRaw = "gen+raw"
	formNone   = "none"

	insertCoupon = "coupons ("
	issueMany    = 8192
	idPrefix     = "00000000-0000-4000-8000-"
)

var (
	errLengthMismatch = xerrors.New("ids and users must have the same length")
	seedTable         = regexp.MustCompile(`\{\w+\}`)
	seedNumber        = regexp.MustCompile(`\bid\(([^()]+)\)`)
	couponIssuedAt    = time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
)

type (
	// issueRoute は、クーポンを発行する経路です。seed は対象者 n 人と、対象外の行を入れます。
	issueRoute struct {
		name string
		seed func(ctx context.Context, t *testing.T, e *pgEnv, n int)
		run  func(ctx context.Context, db *gorm.DB) (issued, error)
	}

	// issued は、発行した ID と受給者の並びです。
	issued struct {
		ids, users []uuid.UUID
		rows       int64
	}

	// affectedCart は、廃番の影響を受けるカートの数です。受給者がいないカートは、Recipient が nil の 1 行にまとまります。
	affectedCart struct {
		Recipient *uuid.UUID `gorm:"column:recipient_user_id"`
		CartCount int64      `gorm:"column:cart_count"`
	}

	feedRow struct {
		ID            uuid.UUID `gorm:"column:id"`
		Code          string    `gorm:"column:code"`
		TotalAmount   int64     `gorm:"column:total_amount"`
		OrderedAt     time.Time `gorm:"column:ordered_at"`
		StatusCode    int16     `gorm:"column:status_code"`
		FirstItemName string    `gorm:"column:first_item_name"`
		ItemCount     int64     `gorm:"column:item_count"`
	}

	purchaseItem struct {
		ProductID   uuid.UUID       `gorm:"column:product_id"`
		ProductName string          `gorm:"column:product_name"`
		Quantity    int32           `gorm:"column:quantity"`
		UnitPrice   decimal.Decimal `gorm:"column:unit_price"`
	}
)

// fixedSQL は、testdata/pg/dml の SQL を、先頭の名前の行を除いて返します。
func fixedSQL(name string) (string, error) {
	b, err := pkgfs.OS{}.ReadFile(filepath.Join("testdata", "pg", "dml", name+".sql"))
	if err != nil {
		return "", err
	}
	_, body, _ := strings.Cut(string(b), "\n")
	return body, nil
}

// execFixed は、固定の SQL を実行し、変えた行の数を返します。
// 引数は $1 からの番号で結び付くので、GORM は SQL を書き換えず、スライスも 1 つの bind のまま送ります。
func execFixed(ctx context.Context, db *gorm.DB, name string, args ...any) (int64, error) {
	body, err := fixedSQL(name)
	if err != nil {
		return 0, err
	}
	res := db.WithContext(ctx).Exec(body, args...)
	return res.RowsAffected, res.Error
}

func queryFixed(ctx context.Context, db *gorm.DB, dest any, name string, args ...any) error {
	body, err := fixedSQL(name)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Raw(body, args...).Scan(dest).Error
}

func insertCoupons(ctx context.Context, db *gorm.DB, ids, users []uuid.UUID) (int64, error) {
	return execFixed(ctx, db, "insert_coupons",
		int16(1), decimal.FromInt(500), int16(1), (*uuid.UUID)(nil), couponIssuedAt.AddDate(1, 0, 0), couponIssuedAt, ids, users)
}

func listAffectedCarts(ctx context.Context, db *gorm.DB, product uuid.UUID, now time.Time) ([]affectedCart, error) {
	var rows []affectedCart
	err := queryFixed(ctx, db, &rows, "discontinue_affected_carts", product, now)
	return rows, err
}

func createImages(ctx context.Context, db *gorm.DB, product uuid.UUID, ids []uuid.UUID, paths []string, sorts []int16) (int64, error) {
	return execFixed(ctx, db, "create_product_images", product, ids, paths, sorts)
}

// listFeed は、購入履歴を新しい順に limit 件返します。after があれば、その次の行から返します。
func listFeed(ctx context.Context, db *gorm.DB, user uuid.UUID, after *feedRow, limit int32) ([]feedRow, error) {
	var (
		rows   []feedRow
		noTime *time.Time
		noID   *uuid.UUID
		codes  []int16
	)
	if after == nil {
		err := queryFixed(ctx, db, &rows, "purchases_feed_first", user, noTime, noTime, codes, noID, limit)
		return rows, err
	}
	err := queryFixed(ctx, db, &rows, "purchases_feed_after",
		user, after.OrderedAt, after.ID, noTime, noTime, codes, noID, limit)
	return rows, err
}

func listPurchaseItems(ctx context.Context, db *gorm.DB, purchase uuid.UUID) ([]purchaseItem, error) {
	var rows []purchaseItem
	err := queryFixed(ctx, db, &rows, "purchase_detail_items", purchase)
	return rows, err
}

// issueCoupons は、利用者ごとに ID を 1 つ作って発行します。利用者が 0 人なら、何も送りません。
func issueCoupons(ctx context.Context, db *gorm.DB, users []uuid.UUID) (issued, error) {
	ids := make([]uuid.UUID, 0, len(users))
	for range users {
		id, err := uuid.New()
		if err != nil {
			return issued{}, err
		}
		ids = append(ids, id)
	}
	rows, err := insertPairs(ctx, db, ids, users)
	return issued{ids: ids, users: users, rows: rows}, err
}

// insertPairs は、ids と users の長さが違えば、送る前に失敗します。現行の SQL は、余った側を黙って落とすためです。
func insertPairs(ctx context.Context, db *gorm.DB, ids, users []uuid.UUID) (int64, error) {
	if len(ids) != len(users) {
		return 0, errLengthMismatch
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return insertCoupons(ctx, db, ids, users)
}

// couponRoute は、退会していない利用者の全員に配る経路です。
func couponRoute() issueRoute {
	return issueRoute{
		name: "coupon",
		seed: func(ctx context.Context, t *testing.T, e *pgEnv, n int) {
			t.Helper()
			e.seedUsers(ctx, t, n)
		},
		run: func(ctx context.Context, db *gorm.DB) (issued, error) {
			users, err := listRecipients(ctx, db)
			if err != nil {
				return issued{}, err
			}
			return issueCoupons(ctx, db, users)
		},
	}
}

// discontinueRoute は、廃番にする商品をカートに入れた利用者に配る経路です。
// 対象の商品のカートには、ゲスト 2 人、退会者、期限切れを混ぜ、別の商品だけのカートも置きます。
func discontinueRoute(t *testing.T) issueRoute {
	t.Helper()
	product := fixedID(t, 1)
	return issueRoute{
		name: "discontinue",
		seed: func(ctx context.Context, t *testing.T, e *pgEnv, n int) {
			t.Helper()
			e.seedUsers(ctx, t, n)
			e.seedCatalog(ctx, t, 2)
			e.seedCarts(ctx, t, n)
		},
		run: func(ctx context.Context, db *gorm.DB) (issued, error) {
			if err := discontinueProduct(ctx, db, product); err != nil {
				return issued{}, err
			}
			carts, err := listAffectedCarts(ctx, db, product, couponIssuedAt)
			if err != nil {
				return issued{}, err
			}
			var users []uuid.UUID
			for _, c := range carts {
				if c.Recipient != nil {
					users = append(users, *c.Recipient)
				}
			}
			return issueCoupons(ctx, db, users)
		},
	}
}

// fixedID は、番号 n の固定の ID です。番号の順と ID の順は同じです。
func fixedID(t *testing.T, n int) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(fmt.Sprintf("%s%012x", idPrefix, n))
	require.NoError(t, err)
	return id
}

// expand は、sql の {表} を試験のスキーマの表に、id(式) をその番号の ID に置き換えます。
func (e *pgEnv) expand(sql string) string {
	sql = seedTable.ReplaceAllStringFunc(sql, func(name string) string { return e.table(strings.Trim(name, "{}")) })
	return seedNumber.ReplaceAllString(sql, "('"+idPrefix+"' || lpad(to_hex($1), 12, '0'))::uuid")
}

func (e *pgEnv) seedSQL(ctx context.Context, t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := e.admin.Exec(ctx, e.expand(sql), args...)
	require.NoError(t, err)
}

// seedUsers は、1 から n までの利用者と、退会した利用者を 1 人入れます。退会者の番号は n + 1 です。
func (e *pgEnv) seedUsers(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {users}
(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, deleted_at)
SELECT id(i), 'first', 'last', 'user-' || i, '000', id(255), 'city', 'street', '000', CASE WHEN i > $1::int THEN now() END
FROM generate_series(1, $1::int + 1) AS i`, n)
}

// seedCatalog は、同じ状態と分類の商品を n 件、番号の大きいほうから入れます。
func (e *pgEnv) seedCatalog(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {product_statuses} (id, name, code, sort_key) VALUES (id(255), 'status', 1, 1)`)
	e.seedSQL(ctx, t, `INSERT INTO {product_categories} (id, name, code, sort_key) VALUES (id(255), 'category', 1, 1)`)
	e.seedSQL(ctx, t, `INSERT INTO {products} (id, name, price, quantity, status_id, category_id)
SELECT id(i), 'p' || i, 100, 10, id(255), id(255) FROM generate_series($1::int, 1, -1) AS i`, n)
}

// seedCarts は、1 から n までの利用者のカートに商品 1 を入れます。退会者・ゲスト 2 人・期限切れのカートにも入れ、
// 商品 2 だけのカートも置きます。
func (e *pgEnv) seedCarts(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {users} (id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code)
SELECT id($1::int + i), 'first', 'last', 'other-' || i, '000', id(255), 'city', 'street', '000' FROM generate_series(2, 3) AS i`, n)
	e.seedSQL(ctx, t, `INSERT INTO {carts} (id, user_id, session_token, expires_at)
SELECT id(i), CASE WHEN i <= $1::int + 3 THEN id(i) END, CASE WHEN i > $1::int + 3 THEN 'guest-' || i END,
CASE WHEN i = $1::int + 2 THEN timestamptz '2000-01-01' ELSE timestamptz '2100-01-01' END
FROM generate_series(1, $1::int + 5) AS i`, n)
	e.seedSQL(ctx, t, `INSERT INTO {cart_items} (id, cart_id, product_id, quantity)
SELECT id(i), id(i), CASE WHEN i = $1::int + 3 THEN id(2) ELSE id(1) END, 1 FROM generate_series(1, $1::int + 5) AS i`, n)
}

// issueOnce は、route を 1 つの tx で実行し、発行の結果とその間の通信を返します。
func (e *pgEnv) issueOnce(ctx context.Context, t *testing.T, route issueRoute) (issued, txpoc.PGWindow) {
	t.Helper()
	var out issued
	mark := e.tap.Mark()
	require.NoError(t, e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		var err error
		out, err = route.run(ctx, db)
		return err
	}))
	return out, e.tap.Since(mark)
}

// measureIssue は、対象者が n 人の環境を作り、同じ接続で 1 回動かした後の、2 回目を測ります。1 回目の往復の数も返します。
func measureIssue(t *testing.T, route issueRoute, n int) (issued, txpoc.PGWindow, int) {
	t.Helper()
	ctx := context.Background()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles(), maxConns: 1})
	route.seed(ctx, t, env, n)
	_, cold := env.issueOnce(ctx, t, route)
	out, warm := env.issueOnce(ctx, t, route)
	assert.Equal(t, 2*n, env.countRows(ctx, t, "coupons"))
	return out, warm, cold.RoundTrips
}

func (e *pgEnv) countRows(ctx context.Context, t *testing.T, table string) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(ctx, "SELECT count(*) FROM "+e.table(table)).Scan(&n))
	return n
}

func checkNoRecipient(route issueRoute) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		route.seed(ctx, t, env, 0)
		out, w := env.issueOnce(ctx, t, route)
		recordPg(t, "PG-S01/"+route.name, pgRecord(formGenRaw, w, map[string]any{
			"businessStatements": w.Statements(), "insertStatements": len(sentEvents(w, insertCoupon)), "insertedRows": out.rows,
		}))
		assert.Zero(t, env.countRows(ctx, t, "coupons"))
	}
}

func checkIssue(route issueRoute, n int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		_, w, cold := measureIssue(t, route, n)
		inserts := sentEvents(w, insertCoupon)
		require.Len(t, inserts, 1)
		require.NotNil(t, inserts[0].BindCount)
		recordPg(t, fmt.Sprintf("PG-S02/%s/%d", route.name, n), pgRecord(formGenRaw, w, map[string]any{
			"businessStatements": w.Statements(), "insertStatements": len(inserts), "insertBinds": *inserts[0].BindCount,
			"insertedRows": tapRows(t, w, insertCoupon), "roundTrips": w.RoundTrips, "coldRoundTrips": cold,
		}))
	}
}

// checkInvariance は、1・3・8,192 人のどれでも、文の数・各文の bind の数とその合計・往復の数が同じことを記録します。
func checkInvariance(route issueRoute) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		_, one, _ := measureIssue(t, route, 1)
		_, three, _ := measureIssue(t, route, 3)
		_, many, _ := measureIssue(t, route, issueMany)
		same := func(of func(txpoc.PGWindow) any) bool {
			return assert.ObjectsAreEqual(of(one), of(three)) && assert.ObjectsAreEqual(of(one), of(many))
		}
		rec := pgRecord(formNone, many, map[string]any{
			"statementsEqual":        same(func(w txpoc.PGWindow) any { return w.Statements() }),
			"bindsPerStatementEqual": same(func(w txpoc.PGWindow) any { return w.Binds() }),
			"bindTotalEqual":         same(func(w txpoc.PGWindow) any { return sum(w.Binds()) }),
			"roundTripsEqual":        same(func(w txpoc.PGWindow) any { return w.RoundTrips }),
		})
		rec.Reached = !one.Unsettled && !three.Unsettled && !many.Unsettled
		recordPg(t, "PG-S02/"+route.name+"/invariance", rec)
		assert.Positive(t, many.RoundTrips)
		assert.NotEmpty(t, many.Binds())
	}
}

func sum(ns []int) int {
	total := 0
	for _, n := range ns {
		total += n
	}
	return total
}

// checkPairs は、n 番目の ID が n 番目の利用者に付き、先にあったクーポンが変わらないことを、別の接続から確かめます。
func checkPairs(route issueRoute, n int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		route.seed(ctx, t, env, n)
		env.seedSQL(ctx, t, `INSERT INTO {coupons}
(id, user_id, discount_kind, discount_value, scope_kind, expires_at, issued_at) VALUES (id(9999), id(1), 2, 10, 1, now(), now())`)
		other := rowRef{table: "coupons", cond: "p.id = $1", args: []any{fixedID(t, 9999).String()}}
		before, err := env.storedRow(ctx, other)
		require.NoError(t, err)
		require.NotEmpty(t, before)

		out, w := env.issueOnce(ctx, t, route)

		var matched int
		require.NoError(t, env.admin.QueryRow(ctx, "SELECT count(*) FROM "+env.table("coupons")+` c
JOIN unnest($1::text[], $2::text[]) AS want (id, user_id) ON c.id = want.id::uuid AND c.user_id = want.user_id::uuid`,
			idTexts(out.ids), idTexts(out.users)).Scan(&matched))
		after, err := env.storedRow(ctx, other)
		require.NoError(t, err)
		recordPg(t, fmt.Sprintf("PG-S03/%s/%d", route.name, n), pgRecord(formGenRaw, w, map[string]any{
			"pairsMatch": matched == len(out.ids), "matchedPairs": matched, "othersUnchanged": before == after,
		}))
		assert.Equal(t, n+1, env.countRows(ctx, t, "coupons"))
	}
}

func idTexts(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}

func TestPgPoCIssueNone(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("販促の対象者が 0 人なら、INSERT を送らない", checkNoRecipient(couponRoute()))
		t.Run("廃番の対象者が 0 人なら、INSERT を送らない", checkNoRecipient(discontinueRoute(t)))
	})
}

func TestPgPoCIssueSet(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		coupon, discontinue := couponRoute(), discontinueRoute(t)
		t.Run("販促の 1 人を、1 文の INSERT で発行する", checkIssue(coupon, 1))
		t.Run("販促の 3 人を、1 文の INSERT で発行する", checkIssue(coupon, 3))
		t.Run("販促の 8,192 人を、1 文の INSERT で発行する", checkIssue(coupon, issueMany))
		t.Run("販促は、人数が違っても文・bind・往復の数が同じ", checkInvariance(coupon))
		t.Run("廃番の 1 人を、1 文の INSERT で発行する", checkIssue(discontinue, 1))
		t.Run("廃番の 3 人を、1 文の INSERT で発行する", checkIssue(discontinue, 3))
		t.Run("廃番の 8,192 人を、1 文の INSERT で発行する", checkIssue(discontinue, issueMany))
		t.Run("廃番は、人数が違っても文・bind・往復の数が同じ", checkInvariance(discontinue))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行ごとに bind を並べると、8,192 人で PostgreSQL の上限を超える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			rows := make([]model.Coupon, issueMany)
			mark := env.tap.Mark()
			built := dryRunGorm(t).
				Select("id", "user_id", "discount_kind", "discount_value", "scope_kind", "scope_target_id", "expires_at", "issued_at").
				Create(&rows)
			require.NoError(t, built.Error)
			w := env.tap.Since(mark)
			recordPg(t, "PG-S02/bind-overflow", pgRecord(formNone, w, map[string]any{
				"builtBinds": len(built.Statement.Vars), "statements": w.Statements(),
			}))
		})
	})
}

func TestPgPoCIssuePairs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		coupon, discontinue := couponRoute(), discontinueRoute(t)
		t.Run("販促の 3 人で、n 番目の ID が n 番目の利用者に付く", checkPairs(coupon, 3))
		t.Run("販促の 8,192 人で、n 番目の ID が n 番目の利用者に付く", checkPairs(coupon, issueMany))
		t.Run("廃番の 3 人で、n 番目の ID が n 番目の利用者に付く", checkPairs(discontinue, 3))
		t.Run("廃番の 8,192 人で、n 番目の ID が n 番目の利用者に付く", checkPairs(discontinue, issueMany))
	})
}

func TestPgPoCIssueLength(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現行の SQL は、長さが違うと、余った ID を黙って落とす", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			ids, users := []uuid.UUID{fixedID(t, 1), fixedID(t, 2), fixedID(t, 3)}, []uuid.UUID{fixedID(t, 11), fixedID(t, 12)}
			mark := env.tap.Mark()
			var rows int64
			err := env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				var err error
				rows, err = insertCoupons(ctx, db, ids, users)
				return err
			})
			require.NoError(t, err)
			recordPg(t, "PG-S04/current-sql", pgRecord(formRaw, env.tap.Since(mark), map[string]any{"insertedRows": rows, "error": nil}))
			assert.Equal(t, 2, env.countRows(ctx, t, "coupons"))
		})

		t.Run("長さを送る前に確かめれば、何も送らずに失敗する", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			var (
				rows int64
				err  error
			)
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) {
				rows, err = insertPairs(
					ctx,
					db,
					[]uuid.UUID{fixedID(t, 1), fixedID(t, 2), fixedID(t, 3)},
					[]uuid.UUID{fixedID(t, 11), fixedID(t, 12)},
				)
			})
			require.ErrorIs(t, err, errLengthMismatch)
			recordPg(t, "PG-S04/guarded", pgRecord(formNone, w, map[string]any{
				"error": "lengthMismatch", "statements": w.Statements(), "insertedRows": rows,
			}))
			assert.Zero(t, env.countRows(context.Background(), t, "coupons"))
		})
	})
}

// seedPurchases は、利用者 1 の同じ時刻の購入 b1〜b3 と、別の利用者の b4 を入れます。
// どの購入にも明細を 3 つ付けます。名前は明細の ID の順に l1〜l3 で、大きいほうから入れます。
func (e *pgEnv) seedPurchases(ctx context.Context, t *testing.T) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {purchase_statuses} (id, name, code, sort_key) VALUES (id(255), 'status', 1, 1)`)
	e.seedSQL(ctx, t, `INSERT INTO {products} (id, name, price, quantity, status_id, category_id)
SELECT id(100 - i), 'l' || i, 100, 10, id(255), id(255) FROM generate_series(1, 3) AS i`)
	e.seedSQL(ctx, t, `INSERT INTO {purchases}
(id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at)
SELECT id(i), 'b' || i, CASE WHEN i = 4 THEN id(2) ELSE id(1) END, id(255), 100, 10, 0, 110, timestamptz '2026-01-02'
FROM (VALUES (2), (3), (1), (4)) AS v (i)`)
	e.seedSQL(ctx, t, `INSERT INTO {purchase_details} (id, purchase_id, product_id, quantity, unit_price)
SELECT id(p * 10 + i), id(p), id(100 - i), i, 100 FROM generate_series(1, 4) AS p, generate_series(3, 1, -1) AS i`)
}

func feedCodes(rows []feedRow) []string {
	codes := make([]string, 0, len(rows))
	for _, row := range rows {
		codes = append(codes, row.Code)
	}
	return codes
}

func TestPgPoCPurchaseFeed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ時刻の購入は、ID の降順で返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedPurchases(ctx, t)
			var (
				rows []feedRow
				err  error
			)
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { rows, err = listFeed(ctx, db, fixedID(t, 1), nil, 10) })
			require.NoError(t, err)
			recordPg(t, "PG-L06/same-time", pgRecord(formRaw, w, map[string]any{"ids": feedCodes(rows)}))
			for _, row := range rows {
				assert.Equal(t, "l1", row.FirstItemName)
				assert.Equal(t, int64(3), row.ItemCount)
				assert.Equal(t, int64(110), row.TotalAmount)
				assert.Equal(t, int16(1), row.StatusCode)
			}
		})

		t.Run("明細は、ID の昇順で返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedPurchases(ctx, t)
			var (
				rows []purchaseItem
				err  error
			)
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { rows, err = listPurchaseItems(ctx, db, fixedID(t, 1)) })
			require.NoError(t, err)
			lines := []string{}
			for i, row := range rows {
				lines = append(lines, row.ProductName)
				assert.Equal(t, i+1, int(row.Quantity))
				assert.Equal(t, fixedID(t, 99-i), row.ProductID)
				assert.Equal(t, "100", row.UnitPrice.String())
			}
			recordPg(t, "PG-L06/line-order", pgRecord(formRaw, w, map[string]any{"lines": lines}))
		})

		t.Run("ページの境が同じ時刻の間に来ても、重複も漏れも無い", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedPurchases(ctx, t)
			pages := [][]string{}
			seen := map[string]int{}
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) {
				var after *feedRow
				for range 3 {
					rows, err := listFeed(ctx, db, fixedID(t, 1), after, 2)
					require.NoError(t, err)
					if len(rows) == 0 {
						return
					}
					pages = append(pages, feedCodes(rows))
					after = &rows[len(rows)-1]
				}
			})
			duplicates := 0
			for _, code := range slices.Concat(pages...) {
				if seen[code]++; seen[code] > 1 {
					duplicates++
				}
			}
			missing := 3 - seen["b1"] - seen["b2"] - seen["b3"] + duplicates
			recordPg(t, "PG-L06/page-boundary", pgRecord(formRaw, w, map[string]any{
				"pages": pages, "duplicates": duplicates, "missing": missing,
			}))
		})
	})
}
