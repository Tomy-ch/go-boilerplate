package main

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixedHead は、固定の SQL を試す断片の前に置く宣言です。
const fixedHead = `package snippet
import (
	"context"
	"database/sql"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)
var _ *gorm.DB
var _, _ any = pgx.Tx(nil), sql.LevelDefault
const one, none, wrong, empty = "SELECT $1", "SELECT 1", "SELECT ?", " "
func pair() (string, int) { return one, 1 }
func use(...any) {}
func both(ctx context.Context, d driver.DatabaseDriver) (context.Context, driver.DatabaseDriver) { return ctx, d }
type repo struct{}
`

// fixedChecker は、d と x を使う文 body を持つ repo.f を、製品のファイルとして調べた checker を返します。g は、名前を付けた driver.Gorm です。
func fixedChecker(t *testing.T, body string) *checker {
	t.Helper()
	body = strings.ReplaceAll(body, "g.", `driver.Gorm(driver.WithQueryName(ctx, "n"), d).`)
	source := fixedHead + "func (repo) f(ctx context.Context, d driver.DatabaseDriver, x int, v any, xs []any) {\n" + body + "\n}\n"
	c, err := checkUnit(snippetUnit(t, source), rdbPath, daoPaths, schema{})
	require.NoError(t, err)
	return c
}

// finds は、body の違反が want を含む 1 件だけかを確かめる試験を返します。want が空なら、違反が無いことを確かめます。
func finds(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		got := fixedChecker(t, body).violations
		require.Len(t, got, min(len(want), 1), got)
		for _, v := range got {
			assert.Contains(t, v.Rule+": "+v.Message, want)
		}
	}
}

func Test_fixedText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の集合が引数の数と合う", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, fixedText(`SELECT "$9", '$8 it''s' FROM t WHERE a = $2 AND b = $1 AND c = $2::int[]`, 2))
			assert.Empty(t, fixedText("SELECT 1 - 2 / 3", 0))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けない文字がある", func(t *testing.T) {
			t.Parallel()
			for _, sql := range []string{"a = ?", "a @> $1", "SELECT 1 -- a", "SELECT /* a */ 1", "SELECT $$a$$", "SELECT 1; SELECT 2", `SELECT E'\''`} {
				assert.Contains(t, fixedText(sql, 0), "書けない文字", sql)
			}
		})

		t.Run("番号と引数の数が合わない", func(t *testing.T) {
			t.Parallel()
			for sql, args := range map[string]int{"a = $1": 0, "a = $2": 1, "a = 1": 1, "a = $0": 1, "a = '$1'": 1} {
				assert.Contains(t, fixedText(sql, args), "番号", sql)
			}
		})

		t.Run("引用符が閉じていない", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, fixedText("SELECT 'a", 0), "閉じていない")
		})
	})
}

func Test_placeholders(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の外の番号を、重なりを除いて小さい順に返す", func(t *testing.T) {
			t.Parallel()
			got, ok := placeholders(`$10, $2, '$3', "$4", $2`)
			assert.True(t, ok)
			assert.Equal(t, []int{2, 10}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号でない $ と、閉じない引用符は読めない", func(t *testing.T) {
			t.Parallel()
			for _, sql := range []string{"$tag$ $1 $tag$", "a$1", "$1$2", "$1AND", "$", `"a`, "$99999999999999999999"} {
				_, ok := placeholders(sql)
				assert.False(t, ok, sql)
			}
		})
	})
}

func Test_unit_fixedArg(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値・ポインタ・一覧・driver.Valuer を持つ型を渡せる", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "&name", "id", "[]string{name}", "time.Now()", "1", "row.CreatedAt")
			for _, e := range es {
				assert.Empty(t, c.fixedArg(e))
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pgx の型は渡せない", finds("_ = g.Exec(one, pgx.NamedArgs{}).Error", "pgx の型"))
		t.Run("SQL を変えるメソッドを持つ型は渡せない", finds("_ = g.Exec(one, struct{ pgx.NamedArgs }{}).Error", "RewriteQuery"))
		t.Run("sql.Named は渡せない", finds(`_ = g.Exec(one, sql.Named("a", v)).Error`, "sql.Named"))
		t.Run("渡る値が分からない型と GORM の型は渡せない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "n", "v", "db", "clause.Column{}", "&clause.Expr{}", "o.ID")
			got := make([]string, 0, len(es))
			for _, e := range es {
				got = append(got, c.fixedArg(e))
			}
			face, gorm := "引数の型が interface で、渡る値が分からない", "引数に、GORM か pgx の型か、sql.Named を渡している"
			assert.Equal(t, []string{face, face, gorm, gorm, gorm, gorm}, got)
		})
	})
}

func Test_receiver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しに続くメソッドだけを、前の呼び出しと一緒に返す", func(t *testing.T) {
			t.Parallel()
			_, es := newChecker(t, "time.Now().Unix()", "row.CreatedAt.Unix()", "len(name)")
			for i, want := range []string{"Unix", "", ""} {
				call, ok := es[i].(*ast.CallExpr)
				require.True(t, ok)
				inner, name := receiver(call)
				assert.Equal(t, want, name)
				assert.Equal(t, want != "", inner != nil)
			}
		})
	})
}

func Test_checker_fixedSQL(t *testing.T) {
	t.Parallel()

	const dest, gorm = "1 つの変数で受け取っていない", ruleGorm + ": "

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 つの形を許し、名前・定数・関数を覚える", func(t *testing.T) {
			t.Parallel()
			c := fixedChecker(t, "_ = g.Exec(none).Error\n_ = g.Raw(one, x).Scan(&x).Error\nfunc() { _ = (g.Raw(one, x)).Take(&x).Error }()")
			assert.Empty(t, c.violations)
			assert.Equal(t, 3, c.operations)
			got := make([][3]string, 0, len(c.fixed))
			for _, u := range c.fixed {
				got = append(got, [3]string{u.name, u.sql, u.function})
			}
			assert.Equal(t, [][3]string{{"n", "none", "repo.f"}, {"n", "one", "repo.f"}, {"n", "one", "repo.f"}}, got)
			assert.Equal(t, violation{File: "snippet.go", Line: 18}, c.fixed[1].violation)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前を付けていない", finds("_ = driver.Gorm(ctx, d).Exec(none).Error", ruleName+": "))
		t.Run("受け取る変数がポインタの値", finds("p := &x\n_ = g.Raw(none).Scan(p).Error", dest))
		t.Run("受け取る変数が interface", finds("_ = g.Raw(none).Take(&v).Error", "interface でない"))
		t.Run("受け取る値が変数でない", finds("_ = g.Raw(none).Scan(&[]int{}).Error", dest))
		t.Run("Take に条件を渡す", finds("_ = g.Raw(none).Take(&x, 1).Error", dest))
		t.Run("Raw の前に別のメソッドがある", finds("_ = g.Debug().Raw(none).Scan(&x).Error", gorm))
		t.Run("Raw が無い", finds("_ = g.Scan(&x).Error", gorm))
		t.Run("Exec の後に続ける", finds("_ = g.Exec(none).Scan(&x).Error", gorm))
		t.Run("driver.Gorm から続けていない", finds("h := driver.Gorm(ctx, d)\n_ = h.Exec(none).Error", gorm))
		t.Run("行を自分で読む", finds("_, _ = g.Raw(none).Rows()", gorm))
	})
}

func Test_checker_fixedStatement(t *testing.T) {
	t.Parallel()

	const constant = "定数の名前で渡していない"

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL をその場で書く", finds(`_ = g.Exec("SELECT 1").Error`, constant))
		t.Run("SQL が変数", finds("s := none\n_ = g.Exec(s).Error", constant))
		t.Run("SQL が関数の中の定数", finds("const s = none\n_ = g.Exec(s).Error", constant))
		t.Run("SQL と引数を関数から渡す", finds("_ = g.Exec(pair()).Error", constant))
		t.Run("引数の一覧を展開する", finds("_ = g.Exec(one, xs...).Error", "一覧の展開"))
		t.Run("SQL が空白だけ", finds("_ = g.Raw(empty).Scan(&x).Error", "空か空白"))
		t.Run("引数の数が合わない", finds("_ = g.Exec(one).Error", "引数の数 0"))
		t.Run("書けない文字がある", finds("_ = g.Exec(wrong).Error", "書けない文字"))
		t.Run("引数の型が分からない", finds("_ = g.Exec(one, v).Error", "interface"))
		t.Run("引数の中に別の操作がある", finds("_ = g.Exec(one, g.Exec(none).RowsAffected).Error", ruleGorm+": "))
	})
}

func Test_checker_fixedResult(t *testing.T) {
	t.Parallel()

	const unread, other = "最初に Error を読んでいない", "RowsAffected のほか"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数から Error と RowsAffected を読む", finds("if r := g.Exec(none); r.Error == nil {\nuse(r.RowsAffected)\n}", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数の Error を読まない", finds("r := g.Exec(none)\nuse(r.RowsAffected)", unread))
		t.Run("変数の RowsAffected を先に読む", finds("r := g.Exec(none)\nuse(r.RowsAffected, r.Error)", unread))
		t.Run("今ある変数に入れる", finds("var r *gorm.DB\nr = g.Exec(none)\n_ = r", "結果の Error を読んでいない"))
		t.Run("変数の Error に代入する", finds("r := g.Exec(none)\nr.Error = nil", "Error に代入"))
		t.Run("その場の Error に代入する", finds("g.Exec(none).Error = nil", "Error に代入"))
		t.Run("変数をほかへ渡す", finds("r := g.Exec(none)\nuse(r.Error, r)", other))
		t.Run("変数から続けて操作する", finds("r := g.Exec(none)\nuse(r.Error, r.Statement)", ruleGorm+": "))
	})
}

func Test_checker_readsFixed(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場で RowsAffected だけを読む", finds("use(g.Exec(none).RowsAffected)", ruleGorm+": *gorm.DB を DAO を通さずに使っている: RowsAffected"))
	})
}

func Test_checker_enclosing(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メソッドには型の名前を付け、関数の外なら空を返す", func(t *testing.T) {
			t.Parallel()
			u := snippetUnit(t, "package snippet\ntype r struct{}\nfunc (*r) A() {}\nfunc (r) B() {}\nfunc C() {}\n")
			c := &checker{unit: u, file: u.files[0]}
			got := make([]string, 0, len(c.file.Decls))
			for _, d := range c.file.Decls {
				got = append(got, c.enclosing(d.Pos()))
			}
			assert.Equal(t, []string{"", "r.A", "r.B", "C"}, got)
		})
	})
}

func Test_checker_nameOf(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定でない名前を付ける", finds("_ = driver.Gorm(driver.WithQueryName(ctx, string(rune(x))), d).Exec(none).Error", ruleName+": "))
		t.Run("ほかの関数で名前を付ける", finds(`_ = driver.Gorm(context.WithValue(ctx, "n", "n"), d).Exec(none).Error`, ruleName+": "))
	})
}

func Test_checker_isDriver(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数を 1 つの呼び出しで渡す形は、固定の SQL と認めない", finds("_ = driver.Gorm(both(ctx, d)).Exec(none).Error", ruleGorm+": "))
	})
}

func Test_checker_operation(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定の SQL の結果を読まない", finds("g.Exec(none)", "結果の Error を読んでいない"))
		t.Run("固定の SQL の結果をほかへ渡す", finds("use(g.Exec(none))", "結果の Error を読んでいない"))
	})
}
