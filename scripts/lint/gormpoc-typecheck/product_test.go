package main

import (
	"go/ast"
	"go/types"
	"maps"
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
	"gorm.io/gen"
	"gorm.io/gorm"
)
var (
	_ = driver.WithQueryName
	_ model.Outbox
	_ gen.Condition
	_ *gorm.DB
	_ time.Time
)
`

// productOptions は、product の見本だけを、製品として調べる引数の値です。
func productOptions(t *testing.T) options {
	t.Helper()
	o := fixtureOptions(t, "good")
	o.all, o.rdb, o.schema = true, rdbPath, schemaPath
	o.skip = []string{rdbPath + "/dao/gen", rdbPath + "/gormpoc"}
	for _, name := range []string{"good", "bad", "idle", "outside"} {
		o.skip = append(o.skip, fixtureRoot+name)
	}
	return o
}

// productRules は、source を製品のファイルとして調べた checker と、違反の規則を返します。
func productRules(t *testing.T, source string) (*checker, string) {
	t.Helper()
	columns, err := readSchema(schemaPath)
	require.NoError(t, err)
	c, err := checkUnit(snippetUnit(t, productHead+source), rdbPath, columns)
	require.NoError(t, err)
	return c, strings.Join(c.rules(), " ")
}

// produces は、q を使う文 body に残る違反の規則が want だけかを確かめる試験を返します。
func produces(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		_, got := productRules(t, "func f(ctx context.Context, db *gorm.DB, ids []int64, name string) {\n"+
			"q := query.Use(db)\n"+body+"\n}\n")
		assert.Equal(t, want, got)
	}
}

// outbox は、名前を付けた ctx で始まる Outbox の操作です。
func outbox(rest string) string {
	return `_ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).` + rest
}

func Test_checkProduct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見本の違反だけを、パッケージからの場所で返す", func(t *testing.T) {
			t.Parallel()
			got, err := checkProduct(fixtureList(t), productOptions(t))
			require.NoError(t, err)
			assert.False(t, got.Passed)
			for i := range got.Violations {
				name, ok := strings.CutPrefix(got.Violations[i].File, fixtureRoot+"product/bad/")
				require.True(t, ok, got.Violations[i])
				got.Violations[i].File = name
			}
			requireWanted(t, "testdata/product/bad/bad.go", got.Violations)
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

		refuses := func(change func(map[string]listed, *options), want string) func(*testing.T) {
			return func(t *testing.T) {
				t.Parallel()
				pkgs, o := maps.Clone(fixtureList(t)), productOptions(t)
				change(pkgs, &o)
				got, err := checkProduct(pkgs, o)
				require.ErrorContains(t, err, want)
				assert.False(t, got.Passed)
			}
		}
		t.Run("操作が 1 つも無い", refuses(func(_ map[string]listed, o *options) {
			o.skip = append(o.skip, fixtureRoot+"product")
		}, errIdle.Error()))
		t.Run("一覧に DAO が無い", refuses(func(pkgs map[string]listed, _ *options) {
			delete(pkgs, rdbPath+systemQuery)
		}, errNoDAO.Error()))
		t.Run("schema が無い", refuses(func(_ map[string]listed, o *options) { o.schema = "none" }, "failed to read schema"))
		t.Run("除くパッケージが一覧に無い", refuses(func(_ map[string]listed, o *options) {
			o.skip = append(o.skip, "none")
		}, errNoSkip.Error()))
		t.Run("読めないパッケージがある", refuses(func(pkgs map[string]listed, _ *options) {
			delete(pkgs, "context")
		}, errNoExport.Error()))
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
{"ImportPath":"m/b","Module":{"Main":true}}
{"ImportPath":"m/b_test [m/b.test]","ForTest":"m/b","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/b.test","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/c","Module":{"Main":true}}
{"ImportPath":"m/d/e","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"m/dd","Module":{"Main":true},"Deps":["gorm.io/gorm"]}
{"ImportPath":"other","Module":{},"Deps":["gorm.io/gorm"]}`))
			require.NoError(t, err)
			got, err := productPackages(pkgs, []string{"m/d"})
			require.NoError(t, err)
			assert.Equal(t, []string{"m/a", "m/b", "m/dd"}, got)
		})
	})
}

func Test_checkUnit(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO の表が schema に無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnit(snippetUnit(t, productHead+"var _ query.Query"), rdbPath, schema{})
			require.ErrorIs(t, err, errNoSchema)
		})
	})
}

func Test_checker_searches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Count を使うファイルでは、別名を使えない", produces(
			"o := q.Outbox.As(\"o\")\n_ = o\n"+strings.Replace(outbox("Count()"), "_ =", "_, _ =", 1), "position position position",
		))
	})
}

func Test_checker_models(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の名前を持つ型と、GORM の型", func(t *testing.T) {
			t.Parallel()
			_, got := productRules(t, "type m struct { gorm.Model }\nfunc (m) TableName() string { return \"\" }\nfunc TableName() {}")
			assert.Equal(t, "model model", got)
		})
	})
}

func Test_checker_paths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO のパッケージを加えて返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{genPath, fieldPath, clausePath, "q"}, (&checker{dao: []string{"q"}}).paths())
		})
	})
}

func Test_checker_isQueryType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どちらの DAO の入口でも真を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "q", "old", "o")
			assert.Equal(t, []bool{true, false, false}, verdicts(es, func(e ast.Expr) bool { return c.isQueryType(c.typeOf(e)) }))
			c.dao = append(c.dao, "go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query")
			assert.True(t, c.isQueryType(c.typeOf(es[1])))
		})
	})
}

func Test_checker_productStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Omit に書いた列を覚える", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Omit(o.Status, name)", "o.WithContext(ctx).Limit(1)")
			assert.True(t, c.productStep(callOf(t, es[0]), selectorOf(t, es[0]).Sel, outboxOf(t, c)))
			assert.Equal(t, []*column{outboxOf(t, c).columns["status"]}, c.op.omitted)
			assert.Equal(t, []string{rulePosition}, c.rules())
			assert.False(t, c.productStep(callOf(t, es[1]), selectorOf(t, es[1]).Sel, outboxOf(t, c)))
		})
	})
}

func Test_schema_apply(t *testing.T) {
	t.Parallel()

	applies := func(s schema, want error) func(*testing.T) {
		return func(t *testing.T) {
			t.Parallel()
			col := &column{}
			err := s.apply(&catalog{tables: map[types.Object]*table{nil: {db: "t", columns: map[string]*column{"a": col}}}})
			require.ErrorIs(t, err, want)
			assert.Equal(t, want == nil, col.hasDefault)
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定値の有無を列に書き、DAO に無い表は無視する", applies(schema{"t": {"a": true}, "u": {}}, nil))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無い", applies(schema{}, errNoSchema))
		t.Run("列が足りない", applies(schema{"t": {}}, errUnmatched))
		t.Run("列の名前が違う", applies(schema{"t": {"b": true}}, errUnmatched))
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
			assert.True(t, got["outbox"]["message_id"])
			assert.False(t, got["outbox"]["id"])
		})
	})
}

func Test_parseSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定値だけを拾い、生成する列と制約は拾わない", func(t *testing.T) {
			t.Parallel()
			got, err := parseSchema("CREATE TABLE public.t (\n    a integer DEFAULT 1 NOT NULL,\n    b text NOT NULL,\n" +
				"    c text GENERATED ALWAYS AS ((b || ' DEFAULT '::text)) STORED,\n    CONSTRAINT k CHECK ((b <> ' DEFAULT '::text))\n);\n" +
				"ALTER TABLE ONLY public.t ALTER COLUMN b SET DEFAULT nextval('s'::regclass);")
			require.NoError(t, err)
			assert.Equal(t, schema{"t": {"a": true, "b": true, "c": false}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない行があれば、その行を付けて失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := parseSchema("CREATE TABLE t (\n    \"A b\" text")
			require.ErrorIs(t, err, errSchemaLine)
			require.ErrorContains(t, err, `"A b" text`)
			_, err = parseSchema("ALTER TABLE t ALTER COLUMN z SET DEFAULT 1;")
			require.ErrorIs(t, err, errSchemaLine)
		})
	})
}
