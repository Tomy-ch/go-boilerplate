package main

import (
	"go/ast"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_checker_literal(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("項目の名前を付けてその場に書いた句の中身を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `clause.Column{Name: "id"}`)
			got, ok := c.literal(es[0], "Column")
			assert.True(t, ok)
			assert.Equal(t, map[string]ast.Expr{"Name": kvOf(t, es[0]).Value}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う型、変数、名前の無い項目では偽を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `clause.Table{Name: "id"}`, "name", `clause.Column{"", "", "", false}`)
			for _, e := range es {
				_, ok := c.literal(e, "Column")
				assert.False(t, ok)
			}
		})

		t.Run("項目の名前が識別子でなければ偽を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `clause.Column{Name: "id"}`)
			kvOf(t, es[0]).Key = &ast.BasicLit{}
			_, ok := c.literal(es[0], "Column")
			assert.False(t, ok)
		})
	})
}

func Test_isClause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("clause の、その名前の型だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "clause.Set{}", "clause.Column{}", "p", "1")
			got := make([]bool, 0, len(es))
			for _, e := range es {
				got = append(got, isClause(c.typeOf(e), "Set"))
			}
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_badClause(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("句の違反を残す", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.badClause(e) }, []ruled{
				{`clause.Set{}`, "clause"},
			})
		})
	})
}

func Test_checker_clause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行のロック、返す列、衝突したときの動作を通し、ほかの句と、列の誤りを違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.clause(e, outboxOf(t, c)) }, []ruled{
				{`clause.Locking{Strength: "UPDATE"}`, ""},
				{`clause.Returning{}`, ""},
				{`clause.Returning{Columns: []clause.Column{{Name: "id"}}}`, ""},
				{`clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, ""},
				{`clause.Limit{}`, "clause"},
				{`name`, "clause"},
				{`clause.Returning{Columns: []clause.Column{{Name: "price"}}}`, "column"},
				{`clause.Locking{"UPDATE", clause.Table{}, ""}`, "clause"},
			})
		})
	})
}

func Test_checker_locking(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の定数だけの句を通し、変数や Raw の表を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				f, _ := c.literal(e, "Locking")
				c.locking(e, f)
			}, []ruled{
				{`clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "NOWAIT"}`, ""},
				{`clause.Locking{Strength: name}`, "clause"},
				{`clause.Locking{Table: clause.Table{Raw: true}}`, "clause"},
				{`clause.Locking{Table: clause.Table{Name: name}}`, "clause"},
			})
		})
	})
}

func Test_checker_onConflict(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象と動作を 1 つずつ書いた形を通し、対象か動作の過不足と、許していない項目を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				f, _ := c.literal(e, "OnConflict")
				c.onConflict(e, f, outboxOf(t, c))
			}, []ruled{
				{`clause.OnConflict{OnConstraint: "x", DoNothing: true}`, ""},
				{`clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.Assignments(map[string]any{"status": "x"})}`, ""},
				{`clause.OnConflict{DoNothing: true}`, "clause"},
				{`clause.OnConflict{OnConstraint: "x"}`, "clause"},
				{`clause.OnConflict{OnConstraint: "x", Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, "clause"},
				{`clause.OnConflict{OnConstraint: "x", DoNothing: true, DoUpdates: clause.Assignments(map[string]any{"status": "x"})}`, "clause"},
				{`clause.OnConflict{OnConstraint: "", DoNothing: true}`, "clause"},
				{`clause.OnConflict{OnConstraint: "x", DoNothing: false}`, "clause"},
				{`clause.OnConflict{OnConstraint: "x", DoNothing: name == ""}`, "clause"},
				{`clause.OnConflict{UpdateAll: true}`, "clause"},
			})
		})
	})
}

func Test_checker_columnNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の列の名前だけの並びを通し、空、変数、ほかの項目、知らない列を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.columnNames(e, outboxOf(t, c)) }, []ruled{
				{`[]clause.Column{{Name: "id"}, {Name: "status"}}`, ""},
				{`[]clause.Column{}`, "empty"},
				{`name`, "clause"},
				{`[]clause.Column{{Name: "id", Raw: true}}`, "clause"},
				{`[]clause.Column{{Name: "price"}}`, "column"},
				{`[]clause.Column(nil)`, "clause"},
			})
		})
	})
}

func Test_checker_returning(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ表のモデルと列だけを通す", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.returning(callOf(t, e).Args, outboxOf(t, c)) }, []ruled{
				{`o.Returning(row, "id", "attempts")`, ""},
				{`o.Returning(*row, "id")`, "value-type"},
				{`o.Returning(&model.Product{}, "id")`, "value-type"},
				{`o.Returning(o, name)`, "position value-type column"},
			})
		})
	})
}

func Test_checker_named(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列が指す列を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `"status"`)
			o := outboxOf(t, c)
			assert.Same(t, o.columns["status"], c.named(es[0], o))
		})

		t.Run("表が決まっていなければ、重ねて違反にしない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `"status"`)
			assert.Nil(t, c.named(es[0], nil))
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない列と変数を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				assert.Nil(t, c.named(e, outboxOf(t, c)))
			}, []ruled{
				{`"price"`, "column"},
				{`name`, "column"},
			})
		})
	})
}

func Test_checker_doUpdates(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Assignments の代入を通し、空の代入、許していない作り方、代入の誤りを違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) { c.doUpdates(e, outboxOf(t, c)) }, []ruled{
				{`clause.Assignments(map[string]any{"status": "x"})`, ""},
				{`clause.Set{}`, "clause"},
				{`clause.Assignments(map[string]any{})`, "empty"},
				{`clause.AssignmentColumns([]string{"id"})`, "clause"},
				{`clause.Assignments(map[string]any{"status": 1})`, "value-type"},
				{`clause.Assignments(nil)`, "clause"},
				{`clause.Set{{Value: 1}}`, "clause"},
				{`clause.Set{{Column: clause.Column{Raw: true}, Value: 1}}`, "clause"},
			})
		})
	})
}

func Test_checker_assignments(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場に書いた map を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `clause.Assignments(map[string]any{"status": "x"})`)
			assert.Same(t, callOf(t, es[0]).Args[0], c.assignments(es[0]))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの形では nil を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", `clause.AssignmentColumns([]string{"id"})`, "clause.Assignments(nil)", "fmt.Sprint(1)", "fmt.Sprint()")
			for _, e := range es {
				assert.Nil(t, c.assignments(e))
			}
		})
	})
}

func Test_checker_update(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ型の値、式、入れようとした行の列を通し、型の違う値と列、ほかの表の列、決められない式を違反にする", func(t *testing.T) {
			t.Parallel()
			assertRules(t, func(c *checker, e ast.Expr) {
				kv := kvOf(t, e)
				c.update(kv.Key, kv.Value, outboxOf(t, c))
			}, []ruled{
				{`map[string]any{"status": "x"}`, ""},
				{`map[string]any{"attempts": o.Attempts.Add(1)}`, ""},
				{`map[string]any{"created_at": field.NewTime("", "").Now()}`, ""},
				{`map[string]any{"attempts": clause.Column{Table: "excluded", Name: "attempts"}}`, ""},
				{`map[string]any{"attempts": 1}`, "value-type"},
				{`map[string]any{"attempts": o.Status}`, "col-type"},
				{`map[string]any{"attempts": p.Quantity}`, "table"},
				{`map[string]any{"attempts": o.Status.Lower()}`, "method"},
				{`map[string]any{"price": 1}`, "column"},
				{`map[string]any{"attempts": gorm.Expr("1")}`, "value-type"},
				{`map[string]any{"attempts": clause.Column{Table: "excluded", Name: "status"}}`, "col-type"},
				{`map[string]any{"attempts": nil}`, "nil"},
				{`map[string]any{"attempts": n}`, "value-type"},
				{`map[string]any{"attempts": clause.Column{Name: "x"}}`, "value-type"},
				{`map[string]any{"attempts": clause.Column{Table: "o", Name: "attempts"}}`, "value-type"},
				{`map[string]any{name: int32(1)}`, "column"},
			})
		})
	})
}

func Test_checker_excludedColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れようとした行の列を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `clause.Column{Table: "excluded", Name: "status"}`)
			o := outboxOf(t, c)
			assert.Same(t, o.columns["status"], c.excludedColumn(es[0], o))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの形では nil を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(
				t,
				"name",
				`clause.Column{Name: "status"}`,
				`clause.Column{Table: "o", Name: "status"}`,
				`clause.Column{Table: "excluded", Alias: "x"}`,
			)
			for _, e := range es {
				assert.Nil(t, c.excludedColumn(e, outboxOf(t, c)))
			}
		})
	})
}
