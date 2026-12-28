package txpoc_test

// sample-api:begin
import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const dmlRoot = "../../../../database/dml"

// realShape は、schema の表の、列・制約・索引の定義を並べます。外部キーと、全文検索の索引は除きます。
// 索引の定義は、表で絞り込んでから読みます。先に読むと、並行して消されるほかのスキーマの索引に届いて失敗します。
const realShape = `
WITH target_indexes AS MATERIALIZED (
    SELECT i.indexrelid, c.relnamespace
    FROM pg_index i
    JOIN pg_class c ON c.oid = i.indrelid
    WHERE c.relnamespace = to_regnamespace($1) AND c.relname = ANY($2)
)
SELECT c.relname || '.' || a.attname || ' ' || format_type(a.atttypid, a.atttypmod)
       || ' notnull=' || a.attnotnull || ' identity=' || a.attidentity::text || ' generated=' || a.attgenerated::text
       || ' default=' || COALESCE(pg_get_expr(d.adbin, d.adrelid), '')
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE c.relnamespace = to_regnamespace($1) AND c.relname = ANY($2) AND a.attnum > 0 AND NOT a.attisdropped
UNION ALL
SELECT c.relname || ' ' || k.conname || ' ' || pg_get_constraintdef(k.oid)
FROM pg_constraint k
JOIN pg_class c ON c.oid = k.conrelid
WHERE c.relnamespace = to_regnamespace($1) AND c.relname = ANY($2) AND k.contype <> 'f'
UNION ALL
SELECT replace(pg_get_indexdef(indexrelid), relnamespace::regnamespace::text || '.', '')
FROM target_indexes
WHERE pg_get_indexdef(indexrelid) NOT LIKE '%gin\_trgm\_ops%'
ORDER BY 1`

func sqlTree(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	tree := fstest.MapFS{}
	for depth := range 4 {
		matches, err := pkgfs.OS{}.Glob(filepath.Join(root, strings.Repeat("*/", depth)+"*.sql"))
		require.NoError(t, err)
		for _, m := range matches {
			b, err := pkgfs.OS{}.ReadFile(m)
			require.NoError(t, err)
			rel, err := filepath.Rel(root, m)
			require.NoError(t, err)
			tree[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b}
		}
	}
	require.NotEmpty(t, tree)
	return tree
}

func loadLedger(t *testing.T) []txpoc.LedgerEntry {
	t.Helper()
	raw, err := pkgfs.OS{}.ReadFile("testdata/ledger.json")
	require.NoError(t, err)
	var doc struct {
		Entries []txpoc.LedgerEntry `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	return doc.Entries
}

func TestTxPoCLedger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳は database/dml から再抽出した (file, name) と双方向に差分 0・重複 0", func(t *testing.T) {
			t.Parallel()

			extracted, err := txpoc.ExtractNamedQueries(sqlTree(t, dmlRoot), "database/dml")
			require.NoError(t, err)

			diff := txpoc.CompareLedger(loadLedger(t), extracted)
			assert.True(t, diff.Empty(), "%+v", diff)
		})
	})
}

func readShape(t *testing.T, schema string, tables []string) []string {
	t.Helper()
	rows, err := admin(t).Query(context.Background(), realShape, schema, tables)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		out = append(out, line)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestPgPoCSchemaCopy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試験の表の列・制約・索引は、実物と一致する", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			tables := []string{
				"outbox", "realtime_stream_sequences", "idempotency_keys", "products", "product_images",
				"users", "carts", "cart_items", "purchases", "purchase_details",
				"product_statuses", "product_categories", "purchase_statuses", "coupons",
			}
			want := readShape(t, "public", tables)
			require.NotEmpty(t, want)
			assert.Equal(t, want, readShape(t, env.schema, tables))
		})
	})
}

func TestPgPoCDMLCopy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試験の固定の SQL は、sqlc が作った文と一致する", func(t *testing.T) {
			t.Parallel()
			files, err := pkgfs.OS{}.Glob("../sqlc/gen/*.gen.sql.go")
			require.NoError(t, err)
			var generated strings.Builder
			for _, f := range files {
				b, err := pkgfs.OS{}.ReadFile(f)
				require.NoError(t, err)
				generated.Write(b)
			}
			copies, err := pkgfs.OS{}.Glob("testdata/pg/dml/*.sql")
			require.NoError(t, err)
			names := map[string]string{}
			for _, f := range copies {
				b, err := pkgfs.OS{}.ReadFile(f)
				require.NoError(t, err)
				head, body, _ := strings.Cut(string(b), "\n")
				name := strings.TrimPrefix(head, "-- ")
				names[filepath.Base(f)] = name
				parts := strings.Split(generated.String(), "-- name: "+name+" :")
				require.Len(t, parts, 2, f)
				statement, _, _ := strings.Cut(parts[1], "`")
				_, statement, _ = strings.Cut(statement, "\n")
				assert.Equal(t, bareSQL(statement), bareSQL(body), f)
			}
			assert.Equal(t, map[string]string{
				"create_product_images.sql":      "CreateProductImagesIfAbsent",
				"discontinue_affected_carts.sql": "SelectDiscontinueAffectedCarts",
				"insert_coupons.sql":             "InsertCoupons",
				"purchase_detail_items.sql":      "ListPurchaseDetailItemsForUser",
				"purchases_feed_after.sql":       "ListPurchasesFeedAfter",
				"purchases_feed_first.sql":       "ListPurchasesFeedFirst",
			}, names)
		})
	})
}

// bareSQL は、sql から、コメントの行と空行と、文末のセミコロン 1 つを除きます。
func bareSQL(sql string) string {
	var lines []string
	for line := range strings.Lines(sql) {
		line = strings.TrimRight(line, " \n")
		if line != "" && !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.Join(lines, "\n"), ";"))
}

// sample-api:end
