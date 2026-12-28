package main

import (
	"go/ast"
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const partHead = "func parts(q *query.Query, on bool) []gen.Condition {\n"

const expandParts = "func parts(q *query.Query, n int) []gen.Condition {\n" +
	"var out []gen.Condition\nout = append(out, q.Outbox.ID.IsNull())\nreturn out\n}\n" +
	"func f(ctx context.Context, q *query.Query, other func(*query.Query, int) []gen.Condition) {\n"

// newSearcher は、検索の書き方を許す checker と、exprs の式を返します。式の中の別名は、検索を許す前に読んであるので使えます。
func newSearcher(t *testing.T, exprs ...string) (*checker, []ast.Expr) {
	t.Helper()
	c, es := newChecker(t, exprs...)
	c.search, c.op = true, &operation{}
	return c, es
}

func newPart(t *testing.T, decl string) (*checker, *ast.FuncDecl) {
	t.Helper()
	u := snippetUnit(t, snippetHead+"}\n"+decl)
	cat, err := newCatalog(u.pkg, queryPath)
	require.NoError(t, err)
	c := &checker{
		unit: u, catalog: cat, dao: []string{queryPath}, search: true, op: &operation{},
		queries: map[types.Object]bool{}, aliases: map[types.Object]alias{}, parts: map[types.Object]*part{},
	}
	fn, ok := u.files[0].Decls[len(u.files[0].Decls)-1].(*ast.FuncDecl)
	require.True(t, ok)
	return c, fn
}

// searched は、source の式に check を当て、残った違反の規則が want だけかを確かめる試験を返します。
func searched(check func(*testing.T, *checker, ast.Expr), source, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, es := newSearcher(t, source)
		check(t, c, es[0])
		assert.Equal(t, want, strings.Join(c.rules(), " "))
	}
}

// parted は、body を持つ部品の関数に残った違反の規則が、want だけかを確かめる試験を返します。
func parted(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, _ := newPart(t, partHead+body+"\n}")
		c.readParts(c.files[0])
		assert.Equal(t, want, strings.Join(c.rules(), " "))
		assert.Equal(t, strings.Count(body, "WithContext("), c.operations)
	}
}

func Test_operation_use(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ場所の同じ表は、1 回だけ覚える", func(t *testing.T) {
			t.Parallel()
			o, a, b := &operation{}, &table{}, &table{}
			o.use(1, a)
			o.use(1, a)
			o.use(1, b)
			o.use(2, a)
			assert.Len(t, o.used, 3)
		})
	})
}

func Test_checker_joined(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検索のときだけ、使ってよい表を足す", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			c.joined(&table{})
			assert.Len(t, c.op.tables, 1)
			c.search = false
			c.joined(&table{})
			assert.Len(t, c.op.tables, 1)
		})
	})
}

func Test_checker_readParts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("部品の関数だけを覚え、使った表を残す", func(t *testing.T) {
			t.Parallel()
			c, fn := newPart(t, partHead+"var out []gen.Condition\nout = append(out, q.Product.Quantity.Gt(0))\nreturn out\n}")
			c.readParts(c.files[0])
			require.Len(t, c.parts, 1)
			used := c.parts[c.info.Defs[fn.Name]].used
			require.Len(t, used, 1)
			assert.Equal(t, "Product", used[0].table.name)
			assert.Empty(t, c.rules())
		})
	})
}

func partKindIs(decl string, order, ok bool) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, fn := newPart(t, decl)
		gotOrder, gotOK := c.partKind(fn)
		assert.Equal(t, []bool{order, ok}, []bool{gotOrder, gotOK})
	}
}

func Test_checker_partKind(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の並びを返す", partKindIs("func f(*query.Query) []gen.Condition { return nil }", false, true))
		t.Run("式の並びを返す", partKindIs("func f(*query.Query) []field.Expr { return nil }", true, true))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が無い", partKindIs("func f() []gen.Condition { return nil }", false, false))
		t.Run("最初の引数が DAO の入口でない", partKindIs("func f(int) []gen.Condition { return nil }", false, false))
		t.Run("並びを返さない", partKindIs("func f(*query.Query) gen.Condition { return nil }", false, false))
		t.Run("ほかの型の並びを返す", partKindIs("func f(*query.Query) []int { return nil }", false, false))
	})
}

func Test_isNamed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パッケージと名前の両方が合う型だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "id", "1")
			assert.True(t, isNamed(c.typeOf(es[0]), "go-boilerplate/pkg/uuid", "UUID"))
			assert.False(t, isNamed(c.typeOf(es[0]), "other", "UUID"))
			assert.False(t, isNamed(c.typeOf(es[0]), "go-boilerplate/pkg/uuid", "Other"))
			assert.False(t, isNamed(c.typeOf(es[1]), "", "int"))
		})
	})
}

func Test_checker_readPart(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数の宣言で始まらない", parted("return nil", "part"))
		t.Run("中身が無い", func(t *testing.T) {
			t.Parallel()
			c, _ := newPart(t, "func f(q *query.Query) []gen.Condition")
			c.readParts(c.files[0])
			assert.Equal(t, []string{rulePart}, c.rules())
		})
		t.Run("組み立てた変数を返さない", parted("var out []gen.Condition\n_ = out\nreturn nil", rulePart+" "+rulePart))
		t.Run("名前の付いた戻り値を、書かずに返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newPart(
				t,
				"func f(q *query.Query) (r []gen.Condition) {\nvar out []gen.Condition\nout = append(out, q.Product.ID.IsNull())\nreturn\n}",
			)
			c.readParts(c.files[0])
			assert.Equal(t, []string{rulePart}, c.rules())
		})
	})
}

func Test_checker_refusePart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文の場所に違反を残す", func(t *testing.T) {
			t.Parallel()
			c, fn := newPart(t, partHead+"return nil\n}")
			c.refusePart(fn.Body.List[0])
			require.Len(t, c.violations, 1)
			assert.Equal(t, c.fset.Position(fn.Body.List[0].Pos()).Line, c.violations[0].Line)
		})
	})
}

func partParamsGive(list, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, fn := newPart(t, "func f("+list+") []gen.Condition { return nil }")
		c.partParams(fn)
		assert.Len(t, c.queries, 1)
		assert.Equal(t, want, strings.Join(c.rules(), " "))
	}
}

func Test_checker_partParams(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO でない値は受け取れる", partParamsGive("q *query.Query, n int, ids ...uuid.UUID", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つめの入口", partParamsGive("q, r *query.Query", "part"))
		t.Run("条件の並び", partParamsGive("q *query.Query, cs ...gen.Condition", "part"))
	})
}

func declares(statement string, want bool) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, fn := newPart(t, "func f() {\n"+statement+"\n}")
		assert.Equal(t, want, c.partVariable(fn.Body.List[0]) != nil)
	}
}

func Test_checker_partVariable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期値の無い変数 1 つ", declares("var a int\n_ = a", true))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言でない文", declares("a := 1\n_ = a", false))
		t.Run("型の宣言", declares("type a int", false))
		t.Run("初期値がある", declares("var a = 1\n_ = a", false))
		t.Run("変数が 2 つ", declares("var a, b int\n_, _ = a, b", false))
		t.Run("宣言が 2 つ", declares("var (\na int\nb int\n)\n_, _ = a, b", false))
	})
}

func Test_checker_isVariable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ変数の名前だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "id", "(id)", "name", "1")
			v := c.object(es[0])
			assert.Equal(t, []bool{true, true, false, false}, verdicts(es, func(e ast.Expr) bool { return c.isVariable(e, v) }))
		})
	})
}

func Test_checker_partStmt(t *testing.T) {
	t.Parallel()

	const add = "out = append(out, q.Product.Quantity.Gt(0))"
	body := func(statement string) string { return "var out []gen.Condition\n" + statement + "\nreturn out" }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件で分けて足す", parted(body("if on {\n"+add+"\n} else if !on {\n"+add+"\n} else {\n"+add+"\n}"), ""))
		t.Run("並び順の部品では、列を足す", func(t *testing.T) {
			t.Parallel()
			c, _ := newPart(t, "func f(q *query.Query) []field.Expr {\nvar out []field.Expr\nout = append(out, q.Product.ID.Desc())\nreturn out\n}")
			c.readParts(c.files[0])
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("if の前の文", parted(body("if x := on; x {\n"+add+"\n}"), "part"))
		t.Run("分岐の条件が DAO の値を使う", parted(body("if q.Product.ID.Desc() != nil {\n"+add+"\n}"), "position"))
		t.Run("分岐の条件の中の操作",
			parted(body("if fmt.Sprint(q.Product.WithContext(nil).Where(q.Product.ID.IsNull()).Delete()) != \"\" {\n"+add+"\n}"), "part"))
		t.Run("繰り返し", parted(body("for on {\n"+add+"\n}"), "part"))
		t.Run("別の値を入れる", parted(body("out = nil"), "part"))
		t.Run("足す条件の誤り", parted(body("out = append(out, q.Product.Name.Like(\"a\"))"), "method"))
	})
}

func appendsTo(statement string, want int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, fn := newPart(t, "func f(a, b []int, n int, add func([]int, int) []int) {\n"+statement+"\n}")
		s, ok := fn.Body.List[0].(*ast.AssignStmt)
		require.True(t, ok)
		assert.Len(t, c.appended(s, c.info.Defs[fn.Type.Params.List[0].Names[0]]), want)
	}
}

func Test_checker_appended(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ変数へ足した式を返す", appendsTo("a = append(a, 1, n)", 2))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の変数へ入れる", appendsTo("b = append(a, 1)", 0))
		t.Run("別の変数に足す", appendsTo("a = append(b, 1)", 0))
		t.Run("展開して足す", appendsTo("a = append(a, b...)", 0))
		t.Run("足す式が無い", appendsTo("a = append(a)", 0))
		t.Run("append でない関数", appendsTo("a = add(a, 1)", 0))
		t.Run("呼び出しでない", appendsTo("a = b", 0))
	})
}

func Test_checker_searchStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Not は許さず、Count は許し、ほかは扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			got := make([]bool, 0, 8)
			for _, name := range []string{"Not", "Count", "Where", "Find"} {
				handled, ok := c.searchStep(&ast.CallExpr{}, name)
				got = append(got, handled, ok)
			}
			assert.Equal(t, []bool{true, false, true, true, false, false, false, false}, got)
		})
	})
}

func expands(arg, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, fn := newPart(t, expandParts+"_, _ = q.Outbox.WithContext(ctx).Where("+arg+"...).Find()\n}")
		c.readParts(c.files[0])
		c.queries[c.info.Defs[fn.Type.Params.List[1].Names[0]]] = true
		c.walk(fn.Body)
		assert.Equal(t, want, strings.Join(c.rules(), " "))
	}
}

func Test_checker_expand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("部品の関数の戻り値を渡す", expands("parts(q, 1)", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場に書いた並び", expands("[]gen.Condition{nil}", "position"))
		t.Run("関数の値の戻り値", expands("other(q, 1)", "position"))
		t.Run("入口を作り直して渡す", expands("parts(query.Use(nil), 1)", "position"))
		t.Run("引数に DAO の値を隠す", expands("parts(q, len(fmt.Sprint(q.Outbox.ID)))", "position"))
	})
}

func Test_checker_isQuery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("覚えた入口の変数だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "q", "old", "query.Use(db)")
			assert.Equal(t, []bool{true, false, false}, verdicts(es, c.isQuery))
		})
	})
}

func Test_checker_finish(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.walk(e) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合した表の列は使える", searched(check, "p.WithContext(ctx).Join(o, o.MessageID.EqCol(p.ID)).Where(o.ID.IsNull()).Count()", ""))
		t.Run("更新では、表の範囲を調べない", searched(check, "p.WithContext(ctx).Where(o.ID.IsNull()).Delete()", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合していない表の列", searched(check, "p.WithContext(ctx).Where(o.ID.IsNull()).Take()", "unjoined"))
		t.Run("後で結合する表の列を、先の結合の条件に使う",
			searched(check, "p.WithContext(ctx).Join(o, t.ID.IsNull()).Join(t, p.ID.IsNull()).Find()", "unjoined"))
		t.Run("結合しない表の列を、結合の条件に使う", searched(check, "p.WithContext(ctx).Join(o, t.ID.IsNull()).Take()", "unjoined"))
		t.Run("Count の前の Select", searched(check, "p.WithContext(ctx).Select(p.Name).Count()", "count"))
		t.Run("部品の関数を使う Take", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			c.op.hasPart = true
			c.finish(ast.NewIdent("Take"))
			assert.Equal(t, []string{rulePart}, c.rules())
		})
	})
}

func Test_checker_checkJoined(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("from から後だけを調べ、調べた分を忘れる", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			c.op.used = []usage{{at: 1}, {at: 2, table: &table{}}}
			c.checkJoined(1)
			assert.Equal(t, []string{ruleUnjoined}, c.rules())
			assert.Equal(t, []usage{{at: 1}}, c.op.used)
		})
	})
}

func Test_checker_searchCondition(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Or と ILIKE だけを扱う", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "field.Or(p.ID.IsNull(), p.Name.IsNull())",
				`field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.RawExpr(), name)`, "field.And()", "p.ID.IsNull()")
			assert.Equal(t, []bool{true, true, false, false}, verdicts(es, c.searchCondition))
			assert.Empty(t, c.rules())
		})
	})
}

func Test_checker_fieldFunction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("field の関数の名前だけを返す", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "field.And()", "p.ID.IsNull()", "gen.Exists(nil)", "p")
			got := make([]string, 0, len(es))
			for _, e := range es {
				_, name := c.fieldFunction(e)
				got = append(got, name)
			}
			assert.Equal(t, []string{"And", "", "", ""}, got)
		})
	})
}

func Test_checker_combine(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.combine(callOf(t, e)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Or の中の And と、その中の Or", searched(check,
			"field.Or(p.ID.IsNull(), field.And(p.Name.IsNull(), field.Or(p.Name.Eq(name), p.ID.Eq(id))))", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が 1 つ", searched(check, "field.Or(p.ID.IsNull())", "combine"))
		t.Run("中の And の引数が 1 つ", searched(check, "field.Or(p.ID.IsNull(), field.And(p.Name.IsNull()))", "combine"))
		t.Run("展開した並び", searched(check, "field.Or([]field.Expr{p.ID, p.Name}...)", "combine"))
		t.Run("中の条件の誤り", searched(check, "field.Or(p.ID.IsNull(), p.ID.EqCol(p.Price))", "col-type"))
	})
}

func Test_checker_ilike(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.ilike(callOf(t, e)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("text の列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Description.RawExpr(), name)`, ""))
		t.Run("character varying の列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.RawExpr(), "%"+name)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の SQL", searched(check, `field.NewUnsafeFieldRaw("? = ?", p.Name.RawExpr(), name)`, "ilike"))
		t.Run("値が足りない", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.RawExpr())`, "ilike"))
		t.Run("RawExpr を通さない列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name, name)`, "ilike"))
		t.Run("加工した列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.Lower().RawExpr(), name)`, "position"))
		t.Run("文字でない列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.ID.RawExpr(), name)`, "col-type"))
		t.Run("文字列でない値", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.RawExpr(), n)`, "value-type"))
		t.Run("値に隠した列", searched(check, `field.NewUnsafeFieldRaw("? ILIKE ?", p.Name.RawExpr(), fmt.Sprint(p.ID))`, "position"))
	})
}
