package main

import (
	"go/ast"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_checker_isChain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO のメソッドの呼び出しだけを操作とみなす", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx)", "o.ID.Desc()", "gen.Exists(nil)", "fmt.Sprint()")
			got := make([]bool, 0, len(es))
			for _, e := range es {
				got = append(got, c.isChain(callOf(t, e)))
			}
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_chain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わりのメソッドまで続く操作の表を返し、操作として数える", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Limit(1).Find")
			s, ok := es[0].(*ast.SelectorExpr)
			require.True(t, ok)
			got, finished := c.chain(&ast.CallExpr{Fun: s})
			assert.Same(t, c.tableRef(selectorOf(t, selectorOf(t, s.X).X).X), got)
			assert.True(t, finished)
			assert.Equal(t, 1, c.operations)
			assert.Empty(t, c.rules())
		})

		t.Run("途中までの操作は、終わっていないと返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Limit(1)")
			_, finished := c.chain(callOf(t, es[0]))
			assert.False(t, finished)
			assert.Zero(t, c.operations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表を決められない始まりと、許していないメソッドを違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				c.chain(callOf(t, e))
			}, []ruled{
				{`q.Outbox.Table("x").WithContext(ctx)`, "position"},
				{`o.Columns(o.ID)`, "position method"},
				{`o.WithContext(ctx).Debug()`, "method"},
			})
		})

		t.Run("関数の値を呼ぶ形は、操作として扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			got, finished := c.chain(&ast.CallExpr{Fun: ast.NewIdent("f")})
			assert.Nil(t, got)
			assert.False(t, finished)
		})
	})
}

func Test_checker_walkAll(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての式を調べる", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "o.ID", "p.ID")
			c.walkAll(es)
			assert.Equal(t, []string{rulePosition, rulePosition}, c.rules())
		})
	})
}

func Test_checker_step(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許した句と引数を通し、引数ごとに違反を見つける", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				assert.True(t, c.step(callOf(t, e), selectorOf(t, e).Sel, outboxOf(t, c)))
			}, []ruled{
				{`o.WithContext(ctx).Select(o.ID)`, ""},
				{`o.WithContext(ctx).Omit(o.ID)`, ""},
				{`o.WithContext(ctx).Order(o.ID)`, ""},
				{`o.WithContext(ctx).Where(o.ID.Eq(1))`, ""},
				{`o.WithContext(ctx).Not(o.ID.Eq(1))`, ""},
				{`o.WithContext(ctx).Join(p, p.ID.EqCol(o.MessageID))`, ""},
				{`o.WithContext(ctx).Clauses(clause.Returning{})`, ""},
				{`o.WithContext(ctx).Limit(1)`, ""},
				{`o.WithContext(ctx).Returning(row, "id")`, ""},
				{`o.WithContext(ctx).Create(row)`, ""},
				{`o.WithContext(ctx).Select(o.ID.Desc())`, "position"},
				{`o.WithContext(ctx).Omit(o.ALL)`, "position"},
				{`o.WithContext(ctx).Order(o.ALL)`, "position"},
				{`o.WithContext(ctx).Where(o.Status.Like("x"))`, "method"},
				{`o.WithContext(ctx).Join(p, p.ID.EqCol(o.ID))`, "col-type"},
				{`o.WithContext(ctx).Clauses(clause.Limit{})`, "clause"},
				{`o.WithContext(ctx).Create()`, "empty"},
			})
		})
	})
}

func Test_checker_notEmpty(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数があれば違反にしない。引数が無ければ違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.notEmpty(callOf(t, e), selectorOf(t, e).Sel) }, []ruled{
				{`p.Name.In("a")`, ""},
				{`p.Name.In()`, "empty"},
			})
		})
	})
}

func Test_checker_misplaced(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の位置に違反を残す", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.misplaced(e) }, []ruled{
				{`p.Name`, "position"},
			})
		})
	})
}

func Test_checker_wantColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列への直接の参照を通し、列でないものを違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.wantColumn(e) }, []ruled{
				{`p.Name`, ""},
				{`q.Product.Name`, ""},
				{`p`, "position"},
				{`p.ALL`, "position"},
				{`name`, "position"},
			})
		})
	})
}

func Test_checker_order(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列と、その並びの向きを通し、式を並びに使えば違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.order(e) }, []ruled{
				{`p.Name`, ""},
				{`p.Name.Desc()`, ""},
				{`p.Name.Asc()`, ""},
				{`p.Name.Lower()`, "position"},
				{`p.Name.Lower().Desc()`, "position"},
			})
		})
	})
}

func Test_checker_join(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表と、結び付ける条件を通し、表でないものと、誤った条件を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.join(callOf(t, e).Args) }, []ruled{
				{`o.WithContext(ctx).Join(p, p.ID.EqCol(o.MessageID))`, ""},
				{`o.WithContext(ctx).Join(row, p.ID.EqCol(p.Price))`, "position col-type"},
			})
		})
	})
}

func Test_checker_columnCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式のメソッドの呼び出しだけを返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.Name.Lower()", "p.Name", "fmt.Sprint()", `field.NewString("", "")`)
			call, s := c.columnCall(es[0])
			assert.Same(t, es[0], call)
			assert.Equal(t, "Lower", s.Sel.Name)
			for _, e := range es[1:] {
				call, s := c.columnCall(e)
				assert.Nil(t, call)
				assert.Nil(t, s)
			}
		})
	})
}

func Test_checker_condition(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許した条件を通し、許していない条件を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.condition(e) }, []ruled{
				{`p.ID.EqCol(p.CategoryID)`, ""},
				{`p.ID.Eq(id)`, ""},
				{`p.Name.In("a", "b")`, ""},
				{`p.Name.IsNotNull()`, ""},
				{`gen.Exists(o.WithContext(ctx))`, ""},
				{`field.Or(p.ID.Eq(id))`, "position"},
				{`p.LockVersion.Add(1).Eq(1)`, "position"},
				{`p.Name.Like("a")`, "method"},
				{`p.Name.NotIn()`, "empty"},
				{`t.Uuids.Eq(v)`, "value-type"},
			})
		})
	})
}

func Test_checker_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせをその場に書いた EXISTS を通す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "gen.Exists(o.WithContext(ctx))")
			assert.True(t, c.exists(es[0]))
			assert.Empty(t, c.rules())
		})

		t.Run("ほかの式は、EXISTS でないと返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.ID", "fmt.Sprint(1)", "p.ID.Desc()")
			for _, e := range es {
				assert.False(t, c.exists(e))
			}
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場に書いていない問い合わせを違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "gen.Exists(nil)")
			assert.True(t, c.exists(es[0]))
			assert.Equal(t, []string{rulePosition}, c.rules())
		})
	})
}

func Test_checker_compare(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB の型が同じ列と式を通し、型の違う列、同じ列、決められない式を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				s := selectorOf(t, e)
				c.compare(callOf(t, e).Args[0], s, c.columnRef(s.X))
			}, []ruled{
				{`p.CreatedAt.LtCol(p.UpdatedAt)`, ""},
				{`p.CreatedAt.LtCol(field.NewTime("", "").Now())`, ""},
				{`p.ID.EqCol(p.Price)`, "col-type"},
				{`p.ID.EqCol(p.ID)`, "tautology"},
				{`p.ID.EqCol(field.NewField("", "id"))`, "position"},
			})
		})
	})
}

func Test_checker_expression(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列、列への足し算、DB の時刻の型を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.Price", "p.LockVersion.Add(1)", `field.NewTime("", "").Now()`)
			for i, want := range []string{"numeric", "integer", timestamptz} {
				db, from, ok := c.expression(es[i])
				assert.True(t, ok)
				assert.Equal(t, want, db)
				assert.Equal(t, i < 2, from != nil)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型を決められない式を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				_, _, ok := c.expression(e)
				assert.False(t, ok)
			}, []ruled{
				{`name`, "position"},
				{`p.Name.Lower()`, "method"},
				{`p.CreatedAt.Add(time.Second)`, "method"},
				{`field.NewString("", "").Lower()`, "position"},
			})
		})
	})
}

func Test_checker_isAddition(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数の列への足し算だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.LockVersion.Add(1)", "p.LockVersion.Sub(1)", "p.LockVersion.Mul(1)", "p.CreatedAt.Add(time.Second)")
			got := make([]bool, 0, len(es))
			for _, e := range es {
				s := selectorOf(t, e)
				got = append(got, c.isAddition(s, c.columnRef(s.X)))
			}
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_isBlankTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の名前を持たない NewTime だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t,
				`field.NewTime("", "")`, `field.NewTime("p", "")`, `field.NewTime("", name)`, `field.NewString("", "")`, "p.CreatedAt",
			)
			got := make([]bool, 0, len(es))
			for _, e := range es {
				got = append(got, c.isBlankTime(e))
			}
			assert.Equal(t, []bool{true, false, false, false, false}, got)
		})
	})
}

func Test_checker_assignment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ表の列への代入を通し、誤った代入を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.assignment(e, outboxOf(t, c)) }, []ruled{
				{`o.Status.Value("x")`, ""},
				{`o.Attempts.Add(1)`, ""},
				{`o.CreatedAt.SetCol(o.NextAttemptAt)`, ""},
				{`o.Status`, "position"},
				{`field.NewString("", "x").Value("x")`, "position"},
				{`p.Name.Value("x")`, "table"},
				{`o.CreatedAt.SetCol(o.Status)`, "col-type"},
				{`o.Status.Null()`, "method"},
				{`o.Status.Zero()`, "method"},
			})
		})
	})
}

func Test_checker_values(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の型と同じ値と、その並びの展開を通し、型の違う値と、違う並びを違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.values(callOf(t, e), c.columnRef(selectorOf(t, e).X)) }, []ruled{
				{`p.Name.In("a", name)`, ""},
				{`p.Name.In([]string{name}...)`, ""},
				{`t.Uuids.Eq(v)`, "value-type"},
				{`t.Uuids.In([]driver.Valuer{v}...)`, "value-type"},
				{`p.Name.In([]string{fmt.Sprint(p.ID)}...)`, "position"},
			})
		})
	})
}

func Test_checker_value(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モデルの型と、NULL を許す列のポインタを外した型を通す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "row.LastError", `"x"`)
			col := outboxOf(t, c).columns["last_error"]
			for _, e := range es {
				c.value(e, col)
			}
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を許さない列へのポインタ、違う型、型の無い nil、中に現れた DAO の値を違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "row.LastError", "n", "1", "nil", "fmt.Sprint(o.ID)")
			col := outboxOf(t, c).columns["status"]
			for _, e := range es {
				c.value(e, col)
			}
			assert.Equal(t, []string{ruleValueType, ruleValueType, ruleValueType, ruleNil, rulePosition}, c.rules())
		})
	})
}
