package main

import (
	"go/ast"
	"go/types"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const exprHead = `package snippet
import (
	"context"
	"database/sql/driver"
	"gorm.io/gorm"
)
type list []string
func (l list) Value() (driver.Value, error) { return []string(l), nil }
type named []string
func (n named) Value() (v driver.Value, err error) { return []string(n), nil }
type other []string
func (o other) Value() (string, error) { return "", nil }
type pointed []string
func (p *pointed) Value() (driver.Value, error) { return []string(*p), nil }
type raw string
type inlined string
var shared inlined
var holder struct{ value inlined }
func (raw) Build() {}
type items[T any] []T
func (i items[T]) Value() (driver.Value, error) { return []T(i), nil }
var _ context.Context
var _ *gorm.DB
const anySQL = "? = ANY(?)"
var changing = "? = ?"
`

// where は、Outbox の Where に条件 e だけを渡す操作です。
func where(e string) string {
	return "_, " + outbox("Where("+e+").Find()")
}

// returning は、式 e を返す daoexpr の関数です。
func returning(e string) string {
	return "func F(c field.String, v string, a any, r raw, e clause.Expr, p []string) field.Expr { return " + e + " }"
}

// inlining は、SQL の式 sql に、直接書く値 v を使える daoexpr の関数です。
func inlining(sql string) string {
	return "func F(c field.String, v inlined) field.Expr { return field.NewUnsafeFieldRaw(" + sql + ", c.RawExpr()) }"
}

func typed(methods string) string {
	return "func F[T any](c interface{ " + methods + " }, v []T) field.Expr { return field.NewUnsafeFieldRaw(anySQL, c.RawExpr(), items[T](v)) }"
}

// daoexprChecker は、daoexpr に decl を書いたパッケージを path で型検査し、調べ終えた checker を返します。
func daoexprChecker(t *testing.T, path, decl string) *checker {
	t.Helper()
	head := exprHead
	for name, imported := range map[string]string{
		"clause.": "gorm.io/gorm/clause", "field.": "gorm.io/gen/field", "decimal.": "go-boilerplate/pkg/decimal", "uuid.": "go-boilerplate/pkg/uuid", "slices.": "slices", "strings.": "strings",
	} {
		if strings.Contains(decl, name) {
			head = strings.Replace(head, "import (", "import (\n"+strconv.Quote(imported), 1)
		}
	}
	c, err := checkUnit(snippetAt(t, path, head+decl), "rdb", daoPaths, schema{})
	require.NoError(t, err)
	return c
}

// exprFunc は、c の関数 F の宣言と型を返します。
func exprFunc(t *testing.T, c *checker) (*ast.FuncDecl, *types.Signature) {
	t.Helper()
	for _, d := range c.files[0].Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "F" {
			def, ok := c.info.Defs[fn.Name].(*types.Func)
			require.True(t, ok)
			return fn, def.Signature()
		}
	}
	require.FailNow(t, "F is not declared")
	return nil, nil
}

// exprArgs は、returning の関数が NewUnsafeFieldRaw の SQL に渡す引数と、その関数の引数を返します。
func exprArgs(t *testing.T, args string) (*checker, []ast.Expr, *types.Tuple) {
	t.Helper()
	c := daoexprChecker(t, "rdb"+exprDir, returning("field.NewUnsafeFieldRaw(anySQL, "+args+")"))
	fn, sig := exprFunc(t, c)
	call := c.exprBody(fn)
	require.NotNil(t, call)
	return c, call.Args[1:], sig.Params()
}

// declared は、daoexpr に関数 decl を書いたときの違反が、want だけかを確かめる試験を返します。
func declared(decl, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, want, strings.Join(daoexprChecker(t, "rdb"+exprDir, decl).rules(), ","))
	}
}

func Test_checker_exprCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の列と、並びの値", produces(where(`daoexpr.ILikeAny(q.Outbox.Status, []string{name})`), ""))
		t.Run("値の型を列で決める部品", produces(where(`daoexpr.EqAny(q.Outbox.MessageID, []uuid.UUID{})`), ""))
		t.Run("Or の中", produces("_, "+outbox("Where(field.Or(daoexpr.ILikeAny(q.Outbox.Status, []string{name}), q.Outbox.ID.Eq(1))).Count()"), ""))
		t.Run("結合する表の列", produces(
			"_, "+outbox("Join(q.RealtimeStreamSequence, daoexpr.ILikeAny(q.RealtimeStreamSequence.StreamID, []string{name})).Find()"), "",
		))
		t.Run("副問い合わせの中で、外側の表の列", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(daoexpr.ILikeAny(q.Outbox.Status, []string{name})))).Find()",
		), ""))
		t.Run("別名とほかの条件と一緒に使う", produces(`o := q.Outbox.As("o")
_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).Not(daoexpr.ILikeAny(o.Status, []string{name})).Find()`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文で使っていない表の列", produces(where(`daoexpr.ILikeAny(q.RealtimeStreamSequence.StreamID, []string{name})`), "unjoined"))
		t.Run("値の型を列で決める部品の、加工した列", produces(where(`daoexpr.EqAny(q.Outbox.Status.Lower(), []string{name})`), "position"))
		t.Run("加工した列", produces(where(`daoexpr.ILikeAny(q.Outbox.Status.Lower(), []string{name})`), "position"))
		t.Run("自作の列", produces(where(`daoexpr.ILikeAny(field.NewString("outbox", "status"), []string{name})`), "position"))
		t.Run("変数に入れた列", produces("col := q.Outbox.Status\n_, "+outbox("Where(daoexpr.ILikeAny(col, []string{name})).Find()"), "position,position"))
		t.Run("値に隠した列", produces(where(`daoexpr.ILikeAny(q.Outbox.Status, []string{q.Outbox.Status.ColumnName().String()})`), "position"))
		t.Run("条件でない位置", produces("_, "+outbox("Select(daoexpr.ILikeAny(q.Outbox.Status, []string{name})).Find()"), "position"))
		t.Run("操作の外", produces("_ = daoexpr.ILikeAny(q.Outbox.Status, []string{name})", "position"))
		t.Run("変数に入れた関数", produces("any := daoexpr.ILikeAny\n_, "+outbox("Where(any(q.Outbox.Status, []string{name})).Find()"), "position"))
		t.Run("名前が同じ、ほかのパッケージの関数", func(t *testing.T) {
			t.Parallel()
			positions := func(call string) int {
				return strings.Count(productRules(t, "func ILikeAny(c field.String, _ []string) field.Expr { return c.IsNull() }\n"+
					"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+outbox(call)+"\n}"), rulePosition)
			}
			assert.Equal(t, positions("Find()")+1, positions(`Where(ILikeAny(q.Outbox.Status, []string{"a"})).Find()`))
		})
		t.Run("個数の決まらない引数の関数", func(t *testing.T) {
			t.Parallel()
			c := daoexprChecker(t, "rdb"+exprDir, `func F(v ...string) field.Expr { return field.NewUnsafeFieldRaw("TRUE") }
func g() { F("a", "b") }`)
			before := len(c.rules())
			for e := range c.info.Types {
				if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 2 {
					assert.True(t, c.exprCall(call))
				}
			}
			assert.Len(t, c.rules(), before+1)
		})
		t.Run("後で結合する表の列を、先の結合の条件に使う", produces("_, "+outbox(
			"Join(q.RealtimeStreamSequence, daoexpr.ILikeAny(q.IdempotencyKey.Scope, []string{name}))."+
				"Join(q.IdempotencyKey, q.IdempotencyKey.ID.IsNull()).Find()",
		), "unjoined"))
	})
}

func Test_checker_exprDecl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"固定の SQL に、列と、変えた値を渡す",
			declared(`func F(c field.String, v []string) field.Expr { return field.NewUnsafeFieldRaw(anySQL, c.RawExpr(), list(v)) }`, ""),
		)
		t.Run("戻り値に名前のある Value を持つ並び", declared(returning(`field.NewUnsafeFieldRaw(anySQL, c.RawExpr(), named(p))`), ""))
		t.Run("英小文字の定数のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? IN ('pending','in_doubt')", c.RawExpr())`), ""))
		t.Run(
			"合計の部品",
			declared(`func F(c field.Int64) field.Field { return field.NewUnsafeFieldRaw("COALESCE(SUM(?), 0)::BIGINT", c.RawExpr()) }`, ""),
		)
		t.Run("小数のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? > 0.5", c.RawExpr())`), ""))
		t.Run("テストと一緒に型検査したパッケージ", func(t *testing.T) {
			t.Parallel()
			c := daoexprChecker(t, "rdb"+exprDir+" [rdb"+exprDir+".test]", returning(`field.NewUnsafeFieldRaw("? = 1", c.RawExpr())`))
			assert.Empty(t, c.rules())
		})
		t.Run("値の型を型引数で決めた列", declared(typed(`field.Expr; Eq(T) field.Expr`), ""))
		t.Run("式を返さない関数", declared(`func F(v []string) int { return len(v) }`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"NULL になり得る合計の部品",
			declared(`func F(c field.Int64) field.Field { return field.NewUnsafeFieldRaw("SUM(?)::BIGINT", c.RawExpr()) }`, "expr"),
		)
		t.Run("引数の SQL", declared(returning(`field.NewUnsafeFieldRaw(v, c.RawExpr())`), "expr"))
		t.Run("引数の足りない SQL", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr())`), "expr"))
		t.Run("番号のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = $1", c.RawExpr())`), "expr"))
		t.Run("注釈のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = 1 -- x", c.RawExpr())`), "expr"))
		t.Run("ブロックコメントのある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = 1 /* x */", c.RawExpr())`), "expr"))
		t.Run("ドル引用のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = $$a$$", c.RawExpr())`), "expr"))
		t.Run("二重引用符のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = \"a\"", c.RawExpr())`), "expr"))
		t.Run("バッククォートのある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = \x60a\x60", c.RawExpr())`), "expr"))
		t.Run("展開した値", declared(returning(`field.NewUnsafeFieldRaw("?", []any{v}...)`), "expr,expr"))
		t.Run("RawExpr を通さない列", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c, v)`), "expr"))
		t.Run("加工した列", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.Lower().RawExpr(), v)`), "expr"))
		t.Run("自作の列", declared(returning(`field.NewUnsafeFieldRaw("? = ?", field.NewString("t", "c").RawExpr(), v)`), "expr"))
		t.Run("開かれる並び", declared(returning(`field.NewUnsafeFieldRaw("? = ANY(?)", c.RawExpr(), p)`), "expr"))
		t.Run(
			"開かれるバイト列",
			declared(`func F(c field.Bytes, v []byte) field.Expr { return field.NewUnsafeFieldRaw("? IN (?)", c.RawExpr(), v) }`, "expr"),
		)
		t.Run("ポインタだけが Value を持つ並び", declared(returning(`field.NewUnsafeFieldRaw(anySQL, c.RawExpr(), pointed(p))`), "expr"))
		t.Run("英小文字のほかがある定数", declared(returning(`field.NewUnsafeFieldRaw("? = 'v1.2'", c.RawExpr())`), "expr"))
		t.Run("定数の中の ?", declared(returning(`field.NewUnsafeFieldRaw("? = 'a?'", c.RawExpr(), v)`), "expr"))
		t.Run("閉じていない引用符", declared(returning(`field.NewUnsafeFieldRaw("? = 'a", c.RawExpr())`), "expr"))
		t.Run("引用符を重ねた定数", declared(returning(`field.NewUnsafeFieldRaw("? = 'a''b'", c.RawExpr())`), "expr"))
		t.Run("接頭辞のある定数", declared(returning(`field.NewUnsafeFieldRaw("? = E'a'", c.RawExpr())`), "expr"))
		t.Run("空の定数", declared(returning(`field.NewUnsafeFieldRaw("? = ''", c.RawExpr())`), "expr"))
		t.Run("型の違う Value を持つ並び", declared(returning(`field.NewUnsafeFieldRaw(anySQL, c.RawExpr(), other(p))`), "expr"))
		t.Run("文字列の後に表の名前のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = 'a' || o.status", c.RawExpr())`), "expr"))
		t.Run("表の名前のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? = o.status", c.RawExpr())`), "expr"))
		t.Run("どの型も受ける列", declared(`func F(c field.Expr) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c.RawExpr()) }`, "expr"))
		t.Run("interface の値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), a)`), "expr"))
		t.Run("GORM の型の値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), e)`), "expr"))
		t.Run("SQL を書き出す型の値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), r)`), "expr"))
		t.Run("SQL を書き出す型に変えた値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), raw(v))`), "expr"))
		t.Run("ほかのパッケージの型に変えた値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), string(v))`), "expr"))
		t.Run("引数でない値", declared(returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), changing)`), "expr"))
		t.Run("ほかの関数で作った式", declared(returning(`c.Eq(v)`), "expr"))
		t.Run("2 文の関数", declared(`func F(c field.String) field.Expr { _ = 1; return field.NewUnsafeFieldRaw("? = 1", c.RawExpr()) }`, "expr"))
		t.Run("メソッド", declared(`func (l list) F(c field.String) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c.RawExpr()) }`, "expr"))
		t.Run("値の型の決まらない列", declared(typed(`field.Expr; Lower() T`), "expr"))
		t.Run("値の型を型引数で決めない列", declared(typed(`field.Expr; Eq(string) field.Expr`), "expr"))
		t.Run("列と違う型引数の値", declared(strings.Replace(typed(`field.Expr; Eq(U) field.Expr`), "[T any]", "[T, U any]", 1), "expr"))
		t.Run("型引数の型でない値", declared(strings.NewReplacer("v []T", "v []string", "items[T](v)", "list(v)").
			Replace(typed(`field.Expr; Eq(T) field.Expr`)), "expr"))
		t.Run("型引数の型の値", declared(
			`func F[T any](c field.String, v T) field.Expr { return field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), v) }`, "expr",
		))
		t.Run(
			"個数の決まらない引数の関数",
			declared(`func F(c ...field.String) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c[0].RawExpr()) }`, "expr"),
		)
		t.Run("式のほかも返す関数", declared(`func F(c field.String) (field.Expr, error) { return c, nil }`, "expr"))
		t.Run("関数の外の式", declared(`var x = field.NewUnsafeFieldRaw("1")`, "position"))
	})
}

func Test_sameElement(t *testing.T) {
	t.Parallel()

	accepts := func(t *testing.T, params string) bool {
		t.Helper()
		_, sig := exprFunc(t, daoexprChecker(t, "rdb"+exprDir, "func F"+params+" int { _ = field.NewString; return 0 }"))
		return sameElement(sig)
	}
	const column = "c interface{ field.Expr; Eq(T) field.Expr }"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型引数が無いか、値がその型の並びなら真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, accepts(t, "(c field.String, v string)"))
			assert.True(t, accepts(t, "[T any]("+column+", v []T)"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型引数が 2 つか、値がほかの型なら偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, accepts(t, "[T, U any]("+column+", v []T)"))
			assert.False(t, accepts(t, "[T any]("+column+", v []string)"))
			assert.False(t, accepts(t, "[T any]("+column+", v T)"))
		})
	})
}

func Test_isTypedColumn(t *testing.T) {
	t.Parallel()

	accepts := func(t *testing.T, column string) bool {
		t.Helper()
		_, sig := exprFunc(t, daoexprChecker(t, "rdb"+exprDir, "func F[T any](c "+column+", v []T) int { _ = field.NewString; return 0 }"))
		return isTypedColumn(sig.Params().At(0).Type())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Eq の値の型が型引数なら真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, accepts(t, "interface{ field.Expr; Eq(T) field.Expr }"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの形なら偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, accepts(t, "field.String"))
			assert.False(t, accepts(t, "field.Expr"))
			assert.False(t, accepts(t, "interface{ field.Expr; In(T) field.Expr }"))
			assert.False(t, accepts(t, "interface{ field.Expr; Eq(string) field.Expr }"))
			assert.False(t, accepts(t, "interface{ field.Expr; Eq() field.Expr }"))
			assert.False(t, accepts(t, "interface{ field.Expr; Eq(T) int }"))
			assert.False(t, accepts(t, "interface{ field.OrderExpr; Eq(T) field.Expr }"))
			assert.False(t, accepts(t, "interface{ field.Expr; Eq(T) field.Expr; Neq(T) field.Expr }"))
			assert.False(t, accepts(t, "interface{ field.Expr; interface{ Extra() }; Eq(T) field.Expr }"))
		})
	})
}

func Test_checker_sampled(t *testing.T) {
	t.Parallel()

	found := func(condition string) string {
		return "_, " + outbox("Find()") + "\nvar d driver.DatabaseDriver\n_ = sample.Find(ctx, nil, d, " + condition + ")"
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見本の表の列と、SQL に直接書く定数", produces(found(`daoexpr.EqConst(sample.Name, "a")`), ""))
		t.Run("見本の表の列に使う部品", produces(found(`daoexpr.EqAny(sample.Name, []string{name})`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの表の列に使う部品", produces(found(`daoexpr.EqAny(q.Outbox.Status, []string{name})`), "position"))
		t.Run("英小文字のほかがある、SQL に直接書く定数", produces(found(`daoexpr.EqConst(sample.Name, "A")`), "expr"))
		t.Run("部品でない条件", produces(found(`sample.Name.Eq(name)`), "position"))
		t.Run("値に隠した列", produces(found(`daoexpr.EqAny(sample.Name, []string{q.Outbox.Status.ColumnName().String()})`), "position"))
		t.Run("製品の操作に使う見本の列", produces(where(`daoexpr.EqAny(sample.Name, []string{name})`), "position"))
	})
}

func Test_checker_isExpr(t *testing.T) {
	t.Parallel()

	c := &checker{expr: "rdb/daoexpr"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("daoexpr と、テストと一緒に型検査した daoexpr を認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, c.isExpr(types.NewPackage("rdb/daoexpr", "daoexpr")))
			assert.True(t, c.isExpr(types.NewPackage("rdb/daoexpr [rdb/daoexpr.test]", "daoexpr")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのパッケージと、パッケージの無いものを認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, c.isExpr(types.NewPackage("other/daoexpr", "daoexpr")))
			assert.False(t, c.isExpr(types.NewPackage("rdb/daoexpr/sub", "sub")))
			assert.False(t, c.isExpr(nil))
		})
		t.Run("daoexpr の場所を決めていないとき、どれも認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, (&checker{}).isExpr(types.NewPackage("", "")))
		})
	})
}

func Test_resultOf(t *testing.T) {
	t.Parallel()

	returns := func(results ...types.Type) *types.Signature {
		vars := make([]*types.Var, len(results))
		for i, r := range results {
			vars[i] = types.NewParam(0, nil, "", r)
		}
		return types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(vars...), false)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("戻り値が 1 つなら、その型を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, types.Typ[types.Int], resultOf(returns(types.Typ[types.Int])))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("戻り値が無いか 2 つなら、無効な型を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, types.Typ[types.Invalid], resultOf(returns()))
			assert.Equal(t, types.Typ[types.Invalid], resultOf(returns(types.Typ[types.Int], types.Typ[types.Int])))
		})
	})
}

func Test_checker_exprBody(t *testing.T) {
	t.Parallel()

	body := func(t *testing.T, decl string) *ast.CallExpr {
		t.Helper()
		c := daoexprChecker(t, "rdb"+exprDir, decl)
		fn, _ := exprFunc(t, c)
		return c.exprBody(fn)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NewUnsafeFieldRaw を返す 1 文なら、その呼び出しを返す", func(t *testing.T) {
			t.Parallel()
			got := body(t, returning(`field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), v)`))
			require.NotNil(t, got)
			assert.Len(t, got.Args, 3)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 文なら nil を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, body(t, `func F() field.Expr { _ = 1; return field.NewUnsafeFieldRaw("1") }`))
		})
		t.Run("return でない 1 文なら nil を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, body(t, `func F() field.Expr { panic("x") }`))
		})
		t.Run("2 つの値を返すなら nil を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, body(t, `func F() (field.Expr, error) { return field.NewUnsafeFieldRaw("1"), nil }`))
		})
		t.Run("ほかの関数の呼び出しなら nil を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, body(t, returning(`c.Eq(v)`)))
		})
	})
}

func Test_checker_exprArg(t *testing.T) {
	t.Parallel()

	allowed := func(t *testing.T, args string) []bool {
		t.Helper()
		c, es, params := exprArgs(t, args)
		return verdicts(es, func(e ast.Expr) bool { return c.exprArg(e, params) })
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の列の RawExpr と、引数の値と、このパッケージの型に変えた値を許す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{true, true, true}, allowed(t, `c.RawExpr(), v, list(p)`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("RawExpr を通さない列と、開かれる並びと、引数でない値と、interface の値を断る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{false, false, false, false}, allowed(t, `c, p, changing, a`))
		})
	})
}

func Test_checker_buildsSQL(t *testing.T) {
	t.Parallel()

	builds := func(t *testing.T, args string) []bool {
		t.Helper()
		c, es, _ := exprArgs(t, args)
		return verdicts(es, c.buildsSQL)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL を書き出す名前のメソッドの無い型では、偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{false, false}, builds(t, `v, list(p)`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL を書き出す名前のメソッドのある型では、真を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{true, true}, builds(t, `r, e`))
		})
	})
}

func Test_spreads(t *testing.T) {
	t.Parallel()

	spread := func(t *testing.T, args string) []bool {
		t.Helper()
		c, es, _ := exprArgs(t, args)
		return verdicts(es, func(e ast.Expr) bool { return spreads(c.typeOf(e)) })
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並びでない値と、driver.Valuer の並びは、開かれない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{false, false, false}, spread(t, `v, list(p), named(p)`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ふつうの並びと、driver.Valuer でない並びは、開かれる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []bool{true, true, true}, spread(t, `p, other(p), pointed(p)`))
		})
	})
}

func Test_checker_exprValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL に直接書く定数", produces(where(`daoexpr.EqConst(q.Outbox.Status, "in_doubt")`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の無い nil", produces(where(`daoexpr.ILikeAny(q.Outbox.Status, nil)`), "nil"))
		t.Run("定数でない、SQL に直接書く値", func(t *testing.T) {
			t.Parallel()
			c := daoexprChecker(t, "rdb"+exprDir, inlining(`"? = '"+string(v)+"'"`)+"\nfunc g(v string) { F(field.String{}, inlined(v)) }")
			for e := range c.info.Types {
				if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 2 && c.exprCall(call) {
					assert.Contains(t, c.rules(), ruleExpr)
					return
				}
			}
			assert.Fail(t, "F is not called")
		})
		t.Run("英小文字のほかがある、SQL に直接書く定数", produces(where(`daoexpr.EqConst(q.Outbox.Status, "a' OR 'a")`), "expr"))
		t.Run("空の、SQL に直接書く定数", produces(where(`daoexpr.NotEqConst(q.Outbox.Status, "")`), "expr"))
	})
}

func Test_checker_exprColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相関した副問い合わせの中の、SQL に直接書く定数", produces(`o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).Where(daoexpr.EqConst(o.Status, "pending")).
	Not(gen.Exists(earlier.WithContext(ctx).Select(earlier.ID).Where(earlier.OrderingKey.EqCol(o.OrderingKey), daoexpr.NotEqConst(earlier.Status, "published")))).Find()`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列でない DB の型の列", produces(where(`daoexpr.ILikeAny(q.Outbox.Headers, []string{name})`), "col-type"))
		t.Run("ほかの列と、SQL に直接書く定数", produces(where(`daoexpr.EqConst(q.Outbox.EventType, "pending")`), "expr"))
		t.Run("ほかの表の status と、SQL に直接書く定数", produces(
			`_, _ = q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "f")).Where(daoexpr.EqConst(q.IdempotencyKey.Status, "pending")).Find()`,
			"expr",
		))
	})
}

func Test_checker_isInlined(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値をそのまま渡す", declared(`func F(c field.String, v string) field.Expr { return field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), v) }`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開した型の、直接書く値", declared("type Public string\n"+strings.Replace(inlining(`"? = '"+string(v)+"'"`), "v inlined", "v Public", 1), "expr"))
	})
}

func Test_checker_exprSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の間に直接書く値", declared(inlining(`"? = '"+string(v)+"'"`), ""))
		t.Run("括弧で囲んだ、直接書く値", declared(inlining(`(("? = '" + (string((v)))) + "'")`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の外に直接書く値", declared(inlining(`"? = "+string(v)+" "`), "expr"))
		t.Run("前にほかの文字のある、直接書く値", declared(inlining(`"? = 'a"+string(v)+"'"`), "expr"))
		t.Run("後ろにほかの文字のある、直接書く値", declared(inlining(`"? = '"+string(v)+"a'"`), "expr"))
		t.Run("引用符の閉じない、直接書く値", declared(inlining(`"? = '"+string(v)+" "`), "expr"))
		t.Run("前に引用符の無い、直接書く値", declared(inlining(`"? = "+string(v)+"'"`), "expr"))
		t.Run("後ろに引用符の残る、直接書く値", declared(inlining(`"? = '"+string(v)+"''"`), "expr"))
		t.Run("後ろに何もつながない、直接書く値", declared(inlining(`"? = '"+string(v)`), "expr"))
		t.Run("変数の SQL", declared(returning(`field.NewUnsafeFieldRaw(changing, c.RawExpr(), v)`), "expr"))
		t.Run("つないだ SQL", declared(returning(`field.NewUnsafeFieldRaw("? = "+v, c.RawExpr())`), "expr"))
		t.Run("空の SQL", declared(returning(`field.NewUnsafeFieldRaw(" ")`), "expr"))
	})
}

func Test_checker_isParam(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数でない変数の、直接書く値", declared(inlining(`"? = '"+string(shared)+"'"`), "expr"))
		t.Run("構造体の項目の、直接書く値", declared(inlining(`"? = '"+string(holder.value)+"'"`), "expr"))
		t.Run("加工した、直接書く値", declared(inlining(`"? = '"+string(v[1:])+"'"`), "expr"))
	})
}
