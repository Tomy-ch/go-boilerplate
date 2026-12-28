package main

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const exprHead = `package snippet
import (
	"context"
	"database/sql/driver"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
func (r raw) Build(b clause.Builder) { b.WriteString(string(r)) }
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

// declared は、daoexpr に関数 decl を書いたときの違反が、want だけかを確かめる試験を返します。
func declared(decl, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, err := checkUnit(snippetAt(t, "rdb"+exprDir, exprHead+decl), "rdb", daoPaths, schema{})
		require.NoError(t, err)
		assert.Equal(t, want, strings.Join(c.rules(), ","))
	}
}

func Test_checker_exprCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の列と、並びの値", produces(where(`daoexpr.ILikeAny(q.Outbox.Status, []string{name})`), ""))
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
		t.Run("文字列でない DB の型の列", produces(where(`daoexpr.ILikeAny(q.Outbox.Headers, []string{name})`), "col-type"))
		t.Run("加工した列", produces(where(`daoexpr.ILikeAny(q.Outbox.Status.Lower(), []string{name})`), "position"))
		t.Run("自作の列", produces(where(`daoexpr.ILikeAny(field.NewString("outbox", "status"), []string{name})`), "position"))
		t.Run("変数に入れた列", produces("col := q.Outbox.Status\n_, "+outbox("Where(daoexpr.ILikeAny(col, []string{name})).Find()"), "position,position"))
		t.Run("型の無い nil", produces(where(`daoexpr.ILikeAny(q.Outbox.Status, nil)`), "nil"))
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
			c, err := checkUnit(snippetAt(t, "rdb"+exprDir, exprHead+
				`func F(v ...string) field.Expr { return field.NewUnsafeFieldRaw("TRUE") }
func g() { F("a", "b") }`), "rdb", daoPaths, schema{})
			require.NoError(t, err)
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
		t.Run("値をそのまま渡す", declared(`func F(c field.String, v string) field.Expr { return field.NewUnsafeFieldRaw("? = ?", c.RawExpr(), v) }`, ""))
		t.Run("列だけを渡す", declared(`func F(c field.Int64) field.Field { return field.NewUnsafeFieldRaw("SUM(?)", c.RawExpr()) }`, ""))
		t.Run("小数のある SQL", declared(returning(`field.NewUnsafeFieldRaw("? > 0.5", c.RawExpr())`), ""))
		t.Run("テストと一緒に型検査したパッケージ", func(t *testing.T) {
			t.Parallel()
			c, err := checkUnit(snippetAt(t, "rdb"+exprDir+" [rdb"+exprDir+".test]", exprHead+
				`func F(c field.String) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c.RawExpr()) }`), "rdb", daoPaths, schema{})
			require.NoError(t, err)
			assert.Empty(t, c.rules())
		})
		t.Run("式を返さない関数", declared(`func F(v []string) int { return len(v) }`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の SQL", declared(returning(`field.NewUnsafeFieldRaw(v, c.RawExpr())`), "expr"))
		t.Run("変数の SQL", declared(returning(`field.NewUnsafeFieldRaw(changing, c.RawExpr(), v)`), "expr"))
		t.Run("つないだ SQL", declared(returning(`field.NewUnsafeFieldRaw("? = "+v, c.RawExpr())`), "expr"))
		t.Run("空の SQL", declared(returning(`field.NewUnsafeFieldRaw(" ")`), "expr"))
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
		t.Run("型引数のある関数", declared(`func F[T any](c field.String, v T) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c.RawExpr()) }`, "expr"))
		t.Run(
			"個数の決まらない引数の関数",
			declared(`func F(c ...field.String) field.Expr { return field.NewUnsafeFieldRaw("? = 1", c[0].RawExpr()) }`, "expr"),
		)
		t.Run("式のほかも返す関数", declared(`func F(c field.String) (field.Expr, error) { return c, nil }`, "expr"))
		t.Run("関数の外の式", declared(`var x = field.NewUnsafeFieldRaw("1")`, "position"))
	})
}
