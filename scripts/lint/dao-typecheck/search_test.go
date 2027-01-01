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

// newSearcher は、検索の書き方を許す checker と、exprs の式を返します。
func newSearcher(t *testing.T, exprs ...string) (*checker, []ast.Expr) {
	t.Helper()
	c, es := newChecker(t, exprs...)
	c.search, c.op = true, &operation{}
	return c, es
}

func newPart(t *testing.T, decl string) (*checker, *ast.FuncDecl) {
	t.Helper()
	u := snippetUnit(t, snippetHead+"}\n"+decl)
	c := &checker{
		unit: u, catalog: importedCatalog(t, u.pkg), dao: []string{queryPath}, driver: rdbPath + driverDir, search: true, op: &operation{},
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
			o.use(usage{at: 1, table: a})
			o.use(usage{at: 1, table: a})
			o.use(usage{at: 1, table: b})
			o.use(usage{at: 2, table: a})
			o.use(usage{at: 2, table: a, name: "x"})
			assert.Equal(t, []usage{{at: 1, table: a}, {at: 1, table: b}, {at: 2, table: a}, {at: 2, table: a, name: "x"}}, o.used)
		})
	})
}

func Test_operation_forget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ場所のものだけを外し、別の場所の同じ表は残す", func(t *testing.T) {
			t.Parallel()
			a := &table{}
			o := &operation{used: []usage{{at: 1, table: a}, {at: 2, table: a}, {at: 4, table: a}}}
			o.forget(&ast.Ident{NamePos: 2, Name: "ab"})
			assert.Equal(t, []usage{{at: 1, table: a}, {at: 4, table: a}}, o.used)
		})
		t.Run("SQL に表の名前が出ない所では、別名の違いを問わない", produces(`o := q.Outbox.As("o")
_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Omit((o.ID)).UpdateSimple((o.Status).Value(name), o.LastError.SetCol(q.Outbox.LastError), q.Outbox.Attempts.Add(1))`, ""))
		t.Run("後の Select で置き換えた列は照合しない",
			produces(scans("N int64 `gorm:\"column:id\"`", "(q.RealtimeStreamSequence.StreamID)).Select(q.Outbox.ID"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表の列への代入", produces("_, "+outbox("UpdateSimple(q.RealtimeStreamSequence.StreamID.Value(name))"), ruleTable))
		t.Run("足し算の右辺に残る、結合していない別名", produces(`o := q.Outbox.As("o")
_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).UpdateSimple(o.Attempts.Add(1))`, ruleUnjoined))
		t.Run("検索のあるファイルで、別の表の列で削除する", produces("_, "+outbox("Count()\n_, ")+
			outbox("Where(q.RealtimeStreamSequence.StreamID.IsNull()).Delete()"), ruleUnjoined))
		t.Run("代入の右辺の別の表", produces("_, "+outbox("UpdateSimple(q.Outbox.OrderingKey.SetCol(q.RealtimeStreamSequence.StreamID))"), ruleUnjoined))
		t.Run("条件と代入の両方で別の表の列を使う", produces("_, "+outbox("Where(q.RealtimeStreamSequence.StreamID.IsNull())."+
			"UpdateSimple(q.RealtimeStreamSequence.StreamID.Value(name))"), "table,unjoined"))
	})
}

func Test_operation_has(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前と表の両方で比べ、表が無ければ名前だけで比べる", func(t *testing.T) {
			t.Parallel()
			a, b := &table{}, &table{}
			o := &operation{tables: []usage{{at: 1, table: a, name: "x"}}}
			got := make([]bool, 0, 5)
			for _, u := range []usage{{table: a, name: "x"}, {name: "x"}, {table: b, name: "x"}, {table: a, name: "y"}, {name: "y"}} {
				got = append(got, o.has(u))
			}
			assert.Equal(t, []bool{true, true, false, false, false}, got)
		})
	})
}

func Test_checker_usageOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名があれば別名を、無ければ DB の表の名前を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "p", "q.Product")
			c.aliases[c.object(es[0])] = alias{name: "x"}
			to := &table{db: "products"}
			assert.Equal(t, usage{at: es[0].Pos(), table: to, name: "x"}, c.usageOf(es[0], to))
			assert.Equal(t, usage{at: es[1].Pos(), table: to, name: "products"}, c.usageOf(es[1], to))
		})
	})
}

func Test_checker_joined(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決まった表だけを足す", func(t *testing.T) {
			t.Parallel()
			c, es := newSearcher(t, "q.Product")
			c.joined(es[0], nil)
			assert.Empty(t, c.op.tables)
			c.joined(es[0], &table{db: "a"})
			c.joined(es[0], &table{db: "b"})
			assert.Len(t, c.op.tables, 2)
			assert.Empty(t, c.rules())
		})
		t.Run("別の名前なら、同じ表を 2 回結合できる", produces(`a, b := q.Outbox.As("a"), q.Outbox.As("b")
_, _ = a.WithContext(driver.WithQueryName(ctx, "f")).Join(b, b.ID.EqCol(a.OrderingSequence)).Select(a.ID).Find()`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ変数を 2 回結合する", produces(`s := q.RealtimeStreamSequence.As("s")
_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Join(s, s.LastSequence.IsNull()).Join(s, s.LastSequence.IsNull()).Find()`, ruleAlias))
		t.Run("別の表に同じ名前を付けて結合する", produces(`o, s := q.Outbox.As("x"), q.RealtimeStreamSequence.As("x")
_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).Join(s, s.LastSequence.IsNull()).Select(o.ID).Find()`, ruleAlias))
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

		t.Run("引数のない Not は拒否し、Count は許し、ほかは扱わない", func(t *testing.T) {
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
		c, fn := newPart(t, expandParts+"_, _ = q.Outbox."+named+".Where("+arg+"...).Find()\n}")
		c.readParts(c.files[0])
		c.queries[c.info.Defs[fn.Type.Params.List[1].Names[0]]] = true
		c.walk(fn.Body)
		assert.Equal(t, want, strings.Join(c.rules(), " "))
	}
}

// joinedParts は、別の表の列を使う部品の関数を、join の後で渡したときの違反を確かめる試験を返します。
func joinedParts(join, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, want, productRules(t, "func parts(q *query.Query) []gen.Condition {\nvar out []gen.Condition\n"+
			"out = append(out, q.RealtimeStreamSequence.StreamID.IsNull())\nreturn out\n}\n"+
			"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+outbox(join+"Where(parts(q)...).Find()")+"\n}\n"))
	}
}

func Test_checker_expand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("部品の関数の戻り値を渡す", expands("parts(q, 1)", ""))
		t.Run("部品の関数が使う表を結合してある", joinedParts("Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.LastSequence.IsNull()).", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("部品の関数が使う表を結合していない", joinedParts("", ruleUnjoined))
		t.Run("部品の関数の副問い合わせが、使う側と同じ名前の表を使う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ruleAlias, productRules(t, "func p(q *query.Query, ctx context.Context) []gen.Condition {\nvar out []gen.Condition\n"+
				"out = append(out, gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))))\nreturn out\n}\n"+
				"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+
				outbox(
					"Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID)).Where(p(q, ctx)...).Find()",
				)+"\n}\n"))
		})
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

func Test_checker_finishAlias(t *testing.T) {
	t.Parallel()

	const start = "o := q.Outbox.As(\"o\")\n_, _ = o.WithContext(driver.WithQueryName(ctx, \"f\"))."
	const join = "Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(o.AggregateID))."

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名の表だけを Find で読む", produces(start+"Find()", ""))
		t.Run("別名の表に結合し、選んだ列を読む", produces(start+join+"Select(o.ID).Find()", ""))
		t.Run("別名の表の行を消す", produces(start+"Where(o.ID.Eq(1)).Delete()", ""))
		t.Run("別名の表に結合し、件数を数える", produces(start+join+"Count()", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名の表に結合し、Select を書かずに読む", produces(start+join+"Find()", "alias"))
		t.Run("副問い合わせで別名の表に結合し、Select を書かない", produces("o := q.Outbox.As(\"o\")\n_, "+outbox("Where(gen.Exists(o.WithContext(ctx)."+
			"Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(o.AggregateID)).Where(o.ID.EqCol(q.Outbox.ID)))).Find()"), "alias"))
		t.Run("別名の表を UpdateSimple で更新する", produces(start+"Where(o.ID.Eq(1)).UpdateSimple(o.EventType.Value(name))", "alias"))
		t.Run("後から登録した表の名前が共有する関連の別名と重なれば一度だけ報告する", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			target := &table{db: "carts", columns: map[string]*column{"id": {}}}
			c.op.tables = []usage{{name: target.db, table: target}}
			c.checkJoinAlias(c.file.Pos(), ".A.Bbbb", target, true)
			c.checkJoinAlias(c.file.Pos(), ".A.Bbbb", target, true)
			assert.Empty(t, c.violations)

			c.op.tables = append(c.op.tables, usage{name: "A__Bbbb", table: target})
			c.finishAlias(c.file.Pos(), "Find")
			require.Len(t, c.violations, 1)
			assert.Equal(t, ruleAlias, c.violations[0].Rule)
			assert.Contains(t, c.violations[0].Message, "重なる: A__Bbbb")
		})
	})
}

func Test_checker_countWithNotExists(t *testing.T) {
	t.Parallel()

	const earlier = `earlier := q.Outbox.As("earlier")` + "\n"
	const exclusion = `Not(gen.Exists(earlier.WithContext(ctx).Select(earlier.ID).Where(earlier.OrderingKey.EqCol(q.Outbox.OrderingKey)))).`
	count := "_, " + outbox("Count()")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相関した NOT EXISTS を条件とする Count を許す", produces(earlier+"_, "+outbox(exclusion+"Count()"), ""))
		t.Run("Count を使うファイルでも Find の NOT EXISTS を許す", produces(earlier+count+"\n_, "+outbox(exclusion+"Find()"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の比較を直接否定して数えない", produces("_, "+outbox("Not(q.Outbox.ID.Eq(1)).Count()"), ruleMethod))
		t.Run("Not に条件を2件渡して数えない", produces(earlier+"_, "+outbox(
			strings.TrimSuffix(exclusion, ").")+", q.Outbox.ID.Eq(1)).Count()",
		), ruleMethod))
		t.Run("否定した副問い合わせを削除条件に使わない", produces(earlier+count+"\n_, "+outbox(exclusion+"Delete()"), ruleMethod))
		t.Run(
			"検索の副問い合わせでは Not を使わない",
			produces(earlier+count+"\n_, "+outbox(
				`Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Not(gen.Exists(earlier.WithContext(ctx).Where(earlier.ID.EqCol(q.Outbox.ID)))))).Find()`,
			), ruleMethod),
		)
		t.Run(
			"否定して絞った結果を Distinct で受けない",
			produces(
				earlier+count+"\nvar projectedIDs []struct { ID int64 `gorm:\"column:id\"` }\n"+
					outbox("Distinct(q.Outbox.ID)."+exclusion+"Scan(&projectedIDs)"),
				ruleDistinct,
			),
		)
	})
}

func Test_checker_finish(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.walk(e) }
	joining := func(write string) string {
		return `s := q.RealtimeStreamSequence.As("s")
_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Join(s, s.LastSequence.IsNull()).` + write
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合した表の列は使える", searched(check, "p."+named+".Join(o, o.MessageID.EqCol(p.ID)).Where(o.ID.IsNull()).Count()", ""))
		t.Run("Order と Limit の間の Offset", searched(check, "p."+named+".Order(p.ID).Offset(1).Limit(1).Find()", ""))
		t.Run("Offset の後の Scan", produces(`var rows []struct{ model.Outbox }
_ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Select(q.Outbox.ALL).Order(q.Outbox.ID).Limit(1).Offset(1).Scan(&rows)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合していない表の列", searched(check, "p."+named+".Where(o.ID.IsNull()).Take()", "unjoined"))
		t.Run("後で結合する表の列を、先の結合の条件に使う",
			searched(check, "p."+named+".Join(o, t.ID.IsNull()).Join(t, p.ID.IsNull()).Select(p.ID).Find()", "unjoined"))
		t.Run("結合しない表の列を、結合の条件に使う", searched(check, "p."+named+".Join(o, t.ID.IsNull()).Select(p.ID).Take()", "unjoined"))
		t.Run(
			"別の表の列で削除できない",
			produces(
				"_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, \"f\")).Where(q.RealtimeStreamSequence.StreamID.IsNull()).Delete()",
				ruleUnjoined,
			),
		)
		t.Run("結合してから Delete できない", produces(joining("Delete()"), ruleMethod))
		t.Run("結合してから UpdateSimple できない", produces(joining("UpdateSimple(q.Outbox.Status.Value(name))"), ruleMethod))
		t.Run("結合してから Create できない", produces(`_ = q.RealtimeStreamSequence.
WithContext(driver.WithQueryName(ctx, "f")).Join(q.Outbox, q.Outbox.ID.IsNull()).Create(&model.RealtimeStreamSequence{StreamID: "a", LastSequence: 1})`, ruleMethod))
		t.Run("Order の無い Offset", searched(check, "p."+named+".Limit(1).Offset(1).Find()", "offset"))
		t.Run("Limit の無い Offset", searched(check, "p."+named+".Order(p.ID).Offset(1).Find()", "offset"))
		t.Run("Offset の後の Take", searched(check, "p."+named+".Order(p.ID).Limit(1).Offset(1).Take()", "offset"))
		t.Run("Offset の後の Delete", searched(check, "p."+named+".Order(p.ID).Limit(1).Offset(1).Delete()", "offset"))
		t.Run("Offset の後の Count", searched(check, "p."+named+".Order(p.ID).Limit(1).Offset(1).Count()", "count offset"))
		t.Run("Order と Limit の無い Offset の後の Count", searched(check, "p."+named+".Offset(1).Count()", "count offset"))
		t.Run("Count の前の Select", searched(check, "p."+named+".Select(p.Name).Count()", "count"))
		t.Run("部品の関数を使う Take", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			c.op.hasPart = true
			c.finish(ast.NewIdent("Take"))
			assert.Equal(t, []string{rulePart}, c.rules())
		})
	})
}

func Test_checker_closeOperation(t *testing.T) {
	t.Parallel()

	const (
		start = `_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).`
		names = `o, s := q.Outbox.As("o"), q.RealtimeStreamSequence.As("s")
` + start
		deep = `o, s, u := q.Outbox.As("o"), q.RealtimeStreamSequence.As("s"), q.Outbox.As("u")
` + start
	)
	lock := func(name string) string {
		return `Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "` + name + `"}}).`
	}
	locks := func(name string) string {
		return names + lock(name) + `Join(s, s.LastSequence.IsNull()).Select(o.ID).Find()`
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副問い合わせで外側の列を使う", produces(names+"Where(gen.Exists(s.WithContext(ctx).Where(s.StreamID.EqCol(o.OrderingKey)))).Take()", ""))
		t.Run("2 段の副問い合わせで一番外側の列を使う", produces(deep+`Where(gen.Exists(s.WithContext(ctx).Where(
gen.Exists(u.WithContext(ctx).Where(u.ID.EqCol(o.OrderingSequence)))))).Take()`, ""))
		t.Run("副問い合わせで、外側で後から結合する表の列を使う", produces(deep+`Where(gen.Exists(u.WithContext(ctx).
Where(u.OrderingKey.EqCol(s.StreamID)))).Join(s, s.LastSequence.IsNull()).Select(o.ID).Find()`, ""))
		t.Run("隣り合う副問い合わせで同じ名前を使う", produces(names+`Where(gen.Exists(s.WithContext(ctx).Where(s.LastSequence.IsNull())),
gen.Exists(s.WithContext(ctx).Where(s.StreamID.IsNull()))).Find()`, ""))
		t.Run("結合した表をロックする", produces(locks("s"), ""))
		t.Run("名前が空なら、ロックする表を絞らない", produces(locks(""), ""))
		t.Run("後のロックで置き換えた名前は照合しない", produces(strings.Replace(locks("s"), start, start+lock("u"), 1), ""))
		t.Run("副問い合わせの結合の条件で外側の列を使う", produces(deep+`Where(gen.Exists(s.WithContext(ctx).
Join(u, u.OrderingKey.EqCol(s.StreamID), u.ID.EqCol(o.OrderingSequence)).Select(s.StreamID))).Take()`, ""))
		t.Run("副問い合わせの中の結合は、外側の書き込みを妨げない", produces(`s, u := q.RealtimeStreamSequence.As("s"), q.Outbox.As("u")
_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(s.WithContext(ctx).
Join(u, u.OrderingKey.EqCol(s.StreamID), u.ID.EqCol(q.Outbox.ID)).Select(s.StreamID))).UpdateSimple(q.Outbox.Status.Value(name))`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外側と別の変数に同じ名前", produces(`o, s := q.Outbox.As("x"), q.RealtimeStreamSequence.As("x")
_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(s.WithContext(ctx).Where(s.StreamID.EqCol(o.OrderingKey)))).Take()`, ruleAlias))
		t.Run(
			"外側と同じ変数を使い回す",
			produces("o := q.Outbox.As(\"o\")\n"+start+"Where(gen.Exists(o.WithContext(ctx).Where(o.ID.IsNull()))).Take()", ruleAlias),
		)
		t.Run("2 段外側と同じ名前", produces(names+`Where(gen.Exists(s.WithContext(ctx).Where(
gen.Exists(o.WithContext(ctx).Where(o.ID.IsNull()))))).Take()`, ruleAlias))
		t.Run("外側で後から結合する表と同じ名前", produces(names+`Where(gen.Exists(s.WithContext(ctx).Where(s.LastSequence.IsNull()))).
Join(s, s.LastSequence.IsNull()).Select(o.ID).Find()`, ruleAlias))
		t.Run("副問い合わせだけが使う、どこにも無い表", produces(deep+"Where(gen.Exists(s.WithContext(ctx).Where(u.ID.IsNull()))).Take()", ruleUnjoined))
		t.Run("結合していない表をロックする", produces(locks("u"), ruleUnjoined))
		t.Run("引用符を付けた名前をロックする", produces(locks(`\"s\"`), ruleClause))
		t.Run("今の表を表す定数でロックする", produces(strings.Replace(locks("u"), `"u"}}`, "clause.CurrentTable}}", 1), ruleClause))
		t.Run("固定でない強さは、表の名前より先に違反になる", produces(strings.Replace(locks("u"), `"UPDATE"`, "name", 1), ruleClause))
		t.Run("副問い合わせの中から外側の表をロックする", produces(names+`Where(gen.Exists(s.WithContext(ctx).
Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}}).Where(s.LastSequence.IsNull()))).Take()`, ruleUnjoined))
	})
}

func Test_checker_checkJoined(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("from から後だけを調べ、調べた分を忘れる", func(t *testing.T) {
			t.Parallel()
			c, _ := newSearcher(t)
			c.op.used = []usage{{at: 1}, {at: 2, name: "x"}}
			c.checkJoined(1)
			assert.Equal(t, []string{ruleUnjoined}, c.rules())
			assert.Equal(t, []usage{{at: 1}}, c.op.used)
		})
		t.Run("結合していない別名の ALL", produces(`x := q.Outbox.As("x")
var r []struct{ model.Outbox }
_ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Select(x.ALL).Scan(&r)`, ruleUnjoined))
		t.Run("内側で後から結合する表を、先の結合の条件に使う", produces(`o, s, u := q.Outbox.As("o"), q.RealtimeStreamSequence.As("s"), q.Outbox.As("u")
_, _ = o.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(s.WithContext(ctx).
Join(q.Outbox, u.ID.IsNull()).Join(u, u.ID.IsNull()).Select(s.StreamID))).Find()`, ruleUnjoined))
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

func Test_within(t *testing.T) {
	t.Parallel()

	e := &ast.BadExpr{From: 3, To: 5}
	assert.False(t, within(2, e))
	assert.True(t, within(3, e))
	assert.True(t, within(4, e))
	assert.False(t, within(5, e))
}
