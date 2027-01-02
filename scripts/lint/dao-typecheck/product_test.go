package main

import (
	"encoding/json"
	"fmt"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const schemaPath = "../../../database/gen/schema.gen.sql"

// productHead は、製品の規則を試す断片の前に置く宣言です。
const productHead = `package snippet
import (
	"context"
	"time"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/uuid"
	"gorm.io/gen"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)
var (
	_ context.Context
	_ = driver.WithQueryName
	_ model.Outbox
	_ gen.ResultInfo
	_ *gorm.DB
	_ schema.Namer
	_, _ any = time.Time{}, uuid.UUID{}
)
`

const bodyHead = "func f(ctx context.Context, db *gorm.DB, ids []int64, name string, t time.Time) {\nq := query.Use(db)\n"

var daoPaths = []string{rdbPath + systemQuery, rdbPath + appQuery}

// productOptions は、product の見本だけを、製品として調べる引数の値です。
func productOptions(t *testing.T) options {
	t.Helper()
	dir := t.TempDir()
	list, err := os.Create(filepath.Join(dir, "list.json")) //nolint:gosec // テストの一時ファイル
	require.NoError(t, err)
	defer func() { require.NoError(t, list.Close()) }()
	enc := json.NewEncoder(list)
	for _, l := range fixtureList(t) {
		require.NoError(t, enc.Encode(l))
	}
	return options{list: list.Name(), out: filepath.Join(dir, "out.json"), rdb: rdbPath, schema: schemaPath, skip: []string{
		rdbPath + "/dao/gen", rdbPath + "/driver", rdbPath + "/pgerror",
		fixtureRoot + "good", fixtureRoot + "bad", fixtureRoot + "idle", fixtureRoot + "outside", fixtureRoot + "implicit", fixtureRoot + "dao",
	}}
}

// checkSample は、見本の表に、既定値のある列が無いものとして調べます。
func checkSample(t *testing.T, name string) *checker {
	t.Helper()
	u := fixtureUnits(t, name)[0]
	columns := schema{}
	for _, tb := range importedCatalog(t, u.pkg).tables {
		columns[tb.db] = map[string]bool{}
		for column := range tb.columns {
			columns[tb.db][column] = false
		}
	}
	c, err := checkUnit(u, rdbPath, []string{queryPath, rdbPath + appQuery}, columns)
	require.NoError(t, err)
	return c
}

// productChecker は、source を製品のファイルとして調べた checker と、source の前に置いた行の数を返します。
func productChecker(t *testing.T, source string) (*checker, int) {
	t.Helper()
	columns, err := readSchema(schemaPath)
	require.NoError(t, err)
	head := productHead
	for name, path := range map[string]string{"clause.": "gorm.io/gorm/clause", "field.": "gorm.io/gen/field", "daoexpr.": rdbPath + exprDir, "sample.": rdbPath + exprDir + sampleDir} {
		if strings.Contains(source, name) {
			head = strings.Replace(head, "import (", "import (\n"+strconv.Quote(path), 1)
		}
	}
	c, err := checkUnit(snippetUnit(t, head+source), rdbPath, daoPaths, columns)
	require.NoError(t, err)
	return c, strings.Count(head, "\n")
}

// productRules は、source を製品のファイルとして調べ、違反の規則を返します。
func productRules(t *testing.T, source string) string {
	t.Helper()
	c, _ := productChecker(t, source)
	return strings.Join(c.rules(), ",")
}

// produces は、q を使う文 body に残る違反の規則が want だけかを確かめる試験を返します。
func produces(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, want, productRules(t, bodyHead+body+"\n}\n"))
	}
}

// producesAt は、q を使う文 body に残る違反が、want に並べた「body の行:規則」だけかを確かめる試験を返します。
func producesAt(body string, want ...string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, head := productChecker(t, bodyHead+body+"\n}\n")
		got := make([]string, 0, len(c.violations))
		for _, v := range c.violations {
			got = append(got, fmt.Sprintf("%d:%s", v.Line-head-strings.Count(bodyHead, "\n"), v.Rule))
		}
		assert.Equal(t, want, got)
	}
}

func misses(body string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, _ := productChecker(t, bodyHead+body+"\n}\n")
		assert.Empty(t, c.violations)
		assert.Equal(t, 1, c.operations)
	}
}

// producesPart は、部品の関数 p のあるファイルで、別名 o の操作 body に残る違反の規則が want だけかを確かめる試験を返します。
func producesPart(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, want, productRules(t, partOfID+partCaller+"o := q.Outbox.As(\"o\")\n_, _ = "+body+"\n}\n"))
	}
}

// outbox は、名前を付けた ctx で始まる Outbox の操作です。
func outbox(rest string) string {
	return `_ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).` + rest
}

func onConflictSet(values string) string {
	return outbox("Clauses(clause.OnConflict{Columns: []clause.Column{{Name: \"id\"}}, DoUpdates: clause.Assignments(map[string]any{" +
		values + "})}).Create(&" + row + ")")
}

func refuses(change func(map[string]listed, *options), want error) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		pkgs, o := maps.Clone(fixtureList(t)), productOptions(t)
		change(pkgs, &o)
		got, err := checkProduct(pkgs, o)
		require.ErrorIs(t, err, want)
		assert.False(t, got.Passed)
	}
}

func Test_checkProduct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外部のテストも含めて、見本の違反だけを、パッケージからの場所で返す", func(t *testing.T) {
			t.Parallel()
			got, err := checkProduct(fixtureList(t), productOptions(t))
			require.NoError(t, err)
			assert.False(t, got.Passed)
			files := map[string][]violation{}
			for _, v := range got.Violations {
				name, ok := strings.CutPrefix(v.File, fixtureRoot+"product/bad/")
				require.True(t, ok, v)
				v.File = name
				files[name] = append(files[name], v)
			}
			assert.Len(t, files, 2)
			requireWanted(t, "testdata/product/bad/bad.go", files["bad.go"])
			requireWanted(t, "testdata/product/bad/external_test.go", files["external_test.go"])
		})

		t.Run("操作が無くてもよいと指定すれば合格する", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.skip, o.allowEmpty = append(o.skip, fixtureRoot+"product"), true
			got, err := checkProduct(fixtureList(t), o)
			require.NoError(t, err)
			assert.Equal(t, result{Passed: true, Violations: []violation{}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作が 1 つも無い", refuses(func(_ map[string]listed, o *options) { o.skip = append(o.skip, fixtureRoot+"product") }, errIdle))
		t.Run("一覧に DAO が無い", refuses(func(pkgs map[string]listed, _ *options) { delete(pkgs, rdbPath+systemQuery) }, errNoDAO))
		t.Run("schema が無い", refuses(func(_ map[string]listed, o *options) { o.schema = "none" }, fs.ErrNotExist))
		t.Run("除くパッケージが一覧に無い", refuses(func(_ map[string]listed, o *options) { o.skip = append(o.skip, "none") }, errNoSkip))
		t.Run("読めないパッケージがある", refuses(func(pkgs map[string]listed, _ *options) {
			bad := pkgs[fixtureRoot+"product/bad"]
			bad.CgoFiles = []string{"c.go"}
			pkgs[fixtureRoot+"product/bad"] = bad
		}, errCgo))
	})
}

func Test_checkTarget(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		dir := ledgerDir(t, "[]")
		t.Run("隣の台帳が読めなければ誤りにする", refuses(func(pkgs map[string]listed, _ *options) {
			good := pkgs[fixtureRoot+"product/good"]
			good.Dir = dir
			pkgs[fixtureRoot+"product/good"] = good
		}, errLedgerDocument))
	})
}

func Test_productPackages(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テストだけが GORM に依存するものも含め、自分のモジュールから選ぶ", func(t *testing.T) {
			t.Parallel()
			pkgs, err := decodeList(strings.NewReader(`
{"ImportPath":"m/a","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/b","Dir":"b","Module":{"Main":true}}
{"ImportPath":"m/b_test [m/b.test]","ForTest":"m/b","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/b.test","Dir":"b","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/c","Module":{"Main":true}}
{"ImportPath":"m/d/e","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/dd","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/a.test","Dir":"a.test","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"other","Module":{},"Deps":["gorm.io/gorm"]}`))
			require.NoError(t, err)
			got, err := productPackages(pkgs, []string{"m/d"})
			require.NoError(t, err)
			assert.Equal(t, []string{"m/a", "m/a.test", "m/b", "m/dd"}, got)
		})
	})
}

func Test_checkUnit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正しい書き方の見本では、すべての操作を数え、違反が無い", func(t *testing.T) {
			t.Parallel()
			c := checkSample(t, "good")
			assert.Equal(t, 7, c.operations)
			assert.Empty(t, c.violations)
		})

		t.Run("常に真になる条件は、見逃す", misses("_, "+outbox("Where(q.Outbox.ID.IsNotNull()).Delete()")))
		t.Run("型の同じ別の列との比較は、見逃す", misses("_, "+outbox("Where(q.Outbox.Status.EqCol(q.Outbox.EventType)).Take()")))
		t.Run("更新する列の書き忘れは、見逃す", misses("_, "+outbox(`Where(q.Outbox.Attempts.Eq(1)).UpdateSimple(q.Outbox.Status.Value("x"))`)))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("誤った書き方の見本では、すべての操作を数え、期待した違反だけを返す", func(t *testing.T) {
			t.Parallel()
			c := checkSample(t, "bad")
			assert.Equal(t, 12, c.operations)
			requireWanted(t, "testdata/bad/bad.go", c.violations)
		})

		t.Run("Update に別の型の値を渡す", produces("_, "+outbox(`Where(q.Outbox.ID.Eq(1)).Update(q.Outbox.Attempts, "x")`), "method"))
		t.Run("メソッドを変数に入れて呼ぶ", producesAt("eq := q.Outbox.Status.Eq\n_, "+outbox(`Where(eq("x")).Take()`), "1:position", "2:position"))
		t.Run(
			"列を変数に入れて比べる",
			producesAt("status := q.Outbox.Status\n_, "+outbox("Where(status.EqCol(q.Outbox.EventType)).Take()"), "1:position", "2:position"),
		)
		t.Run("列を補助の関数に渡す", producesAt("filter := func(c field.String) gen.Condition { return c.Eq(\"x\") }\n_, "+
			outbox("Where(filter(q.Outbox.Status)).Take()"), "1:position", "1:position", "1:position", "2:position"))
		t.Run("独自のインターフェースに入れて呼ぶ", produces("type taker interface{ Take() (*model.Outbox, error) }\n"+
			"var x taker = q.Outbox.WithContext(driver.WithQueryName(ctx, \"f\"))\n_, _ = x.Take()", "unfinished"))
		t.Run("DO を別の表のものに差し替える", producesAt("do := q.Outbox.WithContext(driver.WithQueryName(ctx, \"f\"))\n"+
			"do.DO = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, \"f\")).DO\n_, _ = do.Take()", "1:unfinished", "2:position", "2:position", "3:position"))
		t.Run("別の表の列の値を、衝突したときの更新に使う", produces(onConflictSet(`"id": q.RealtimeStreamSequence.StreamID`), "table"))
		t.Run("NULL を許す列に、衝突したときの更新で型の無い nil を入れる", produces(onConflictSet(`"last_error": nil`), "nil"))

		t.Run("DAO の表が schema に無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnit(snippetUnit(t, productHead+"var _ query.Query"), rdbPath, daoPaths, schema{})
			require.ErrorIs(t, err, errNoSchema)
		})

		t.Run("1 つのファイルで 2 つの DAO を使う", func(t *testing.T) {
			t.Parallel()
			columns, err := readSchema(schemaPath)
			require.NoError(t, err)
			c, err := checkUnit(snippetUnit(t, productHead+"var _ query.Query"), rdbPath, []string{daoPaths[0], daoPaths[0]}, columns)
			require.NoError(t, err)
			require.Len(t, c.violations, 2)
			assert.Equal(t, "1 つのファイルで、2 つの DAO を使っている", c.violations[0].Message)
		})
	})
}

func Test_checker_searches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Count を使うファイルでは、Not を使えない", produces("_, "+outbox("Not(q.Outbox.ID.Eq(1)).Count()"), "method"))
		t.Run("部品の関数を使うファイルでは、Not を使えない", func(t *testing.T) {
			t.Parallel()
			got := productRules(t, "func p(q *query.Query) []gen.Condition {\nvar out []gen.Condition\nreturn out\n}\n"+
				"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+outbox("Where(p(q)...).Not(q.Outbox.ID.Eq(1)).Find()")+"\n}")
			assert.Equal(t, "method", got)
		})
	})
}

func Test_checker_models(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の名前を持つ型と、GORM の型と関数", func(t *testing.T) {
			t.Parallel()
			got := productRules(t, "type m struct { gorm.Model }\nfunc (m) TableName() string { return \"\" }\n"+
				"func TableName() {}\nfunc (m) Other() {}\ntype n struct{}\nfunc (n) TableName(schema.Namer) (name string) { return \"\" }\nvar _ = gorm.G[m](nil)\nvar _ query.Query")
			assert.Equal(t, "model,model,model,model,position", got)
		})
	})
}

func Test_namesTable(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の名前を返す形でないメソッド", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "position", productRules(t, "type m struct{}\nfunc (m) TableName() int { return 0 }\nvar _ query.Query"))
		})
	})
}

func Test_readColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の行だけを足し、読めない行なら偽を返す", func(t *testing.T) {
			t.Parallel()
			got := map[string]bool{}
			assert.True(t, readColumn(got, "a integer DEFAULT 1 NOT NULL,"))
			assert.True(t, readColumn(got, "b text GENERATED ALWAYS AS ((a || ' DEFAULT '::text)) STORED,"))
			assert.True(t, readColumn(got, "CONSTRAINT k CHECK ((b <> ' DEFAULT '::text))"))
			assert.False(t, readColumn(got, `"A b" text`))
			assert.Equal(t, map[string]bool{"a": true, "b": false}, got)
		})
	})
}

func applies(s schema, hasDefault bool, want error) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		col := &column{hasDefault: want == nil && !hasDefault}
		err := s.apply(&catalog{tables: map[types.Object]*table{nil: {db: "t", columns: map[string]*column{"a": col}}}})
		require.ErrorIs(t, err, want)
		assert.Equal(t, hasDefault, col.hasDefault)
	}
}

func Test_schema_apply(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定値の有無を列に書き、DAO に無い表は無視する", applies(schema{"t": {"a": true}, "u": {}}, true, nil))
		t.Run("既定値が無いことも書く", applies(schema{"t": {"a": false}}, false, nil))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無い", applies(schema{}, false, errNoSchema))
		t.Run("列が足りない", applies(schema{"t": {}}, false, errUnmatched))
		t.Run("列の名前が違う", applies(schema{"t": {"b": true}}, false, errUnmatched))
	})
}

func Test_readSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("commit 済みの schema から、既定値のある列を読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSchema(schemaPath)
			require.NoError(t, err)
			assert.Equal(t, map[string]bool{"stream_id": false, "last_sequence": false}, got["realtime_stream_sequences"])
			hasDefault, ok := got["outbox"]["id"]
			assert.Equal(t, []bool{true, true, false}, []bool{got["outbox"]["message_id"], ok, hasDefault})
		})
	})
}

func unread(text, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		_, err := parseSchema(text)
		require.ErrorIs(t, err, errSchemaLine)
		require.ErrorContains(t, err, want)
	}
}

func Test_parseSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定値だけを拾い、生成する列と制約は拾わない", func(t *testing.T) {
			t.Parallel()
			got, err := parseSchema("CREATE TABLE public.t (\n    a integer DEFAULT 1 NOT NULL,\n    b text NOT NULL,\n" +
				"    c text GENERATED ALWAYS AS ((b || ' DEFAULT '::text)) STORED,\n    CONSTRAINT k CHECK ((b <> ' DEFAULT '::text))\n);\n" +
				"ALTER TABLE ONLY public.t ALTER COLUMN b SET DEFAULT ' ADD GENERATED ';\nALTER TABLE t ALTER COLUMN c SET STATISTICS 1;\n" +
				"ALTER TABLE t ADD CONSTRAINT l CHECK ((b <> ' ALTER COLUMN a SET DEFAULT x'::text));\n" +
				"COMMENT ON COLUMN t.b IS 'use SET DEFAULT here';")
			require.NoError(t, err)
			assert.Equal(t, schema{"t": {"a": true, "b": true, "c": false}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ名前の表", unread("CREATE TABLE a.t (\n    a integer\n);\nCREATE TABLE b.t (", "b.t"))
		t.Run("閉じていない表", unread("CREATE TABLE t (\n    a integer", "EOF"))
		t.Run("読めない列", unread("CREATE TABLE t (\n    \"A b\" text", `"A b" text`))
		t.Run("読んでいない列の既定値", unread("ALTER TABLE t ALTER COLUMN z SET DEFAULT 1;", "COLUMN z"))
		t.Run("列の後で改行した既定値", unread("ALTER TABLE t ALTER COLUMN a\nSET DEFAULT 1;", "COLUMN a"))
		t.Run("値の前で改行した既定値", unread("ALTER TABLE t ALTER COLUMN a SET DEFAULT\n1;", "COLUMN a"))
		t.Run("読めない既定値", unread("ALTER TABLE t ALTER COLUMN \"a\" SET DEFAULT 1;", `COLUMN "a"`))
	})
}
