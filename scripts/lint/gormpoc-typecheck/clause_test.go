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
			got := verdicts(es, func(e ast.Expr) bool { return isClause(c.typeOf(e), "Set") })
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_badClause(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) { c.badClause(e) }

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("句の違反を残す", ruled(check, `clause.Set{}`, "clause"))
	})
}

func Test_checker_clause(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.clause(e, outboxOf(t, c)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行のロック", ruled(check, `clause.Locking{Strength: "UPDATE"}`, ""))
		t.Run("すべての列を返す", ruled(check, `clause.Returning{}`, ""))
		t.Run("空の列の並びで、すべての列を返す", ruled(check, `clause.Returning{Columns: []clause.Column{}}`, ""))
		t.Run("列を返す", ruled(check, `clause.Returning{Columns: []clause.Column{{Name: "id"}}}`, ""))
		t.Run("衝突したときの動作", ruled(check, `clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの句", ruled(check, `clause.Limit{}`, "clause"))
		t.Run("変数", ruled(check, `name`, "clause"))
		t.Run("知らない列を返す", ruled(check, `clause.Returning{Columns: []clause.Column{{Name: "price"}}}`, "column"))
		t.Run("項目の名前が無い", ruled(check, `clause.Locking{"UPDATE", clause.Table{}, ""}`, "clause"))
	})
}

func Test_checker_locking(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) {
		f, _ := c.literal(e, "Locking")
		c.locking(e, f)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の定数だけ", ruled(check, `clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "NOWAIT"}`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数の強さ", ruled(check, `clause.Locking{Strength: name}`, "clause"))
		t.Run("Raw の表", ruled(check, `clause.Locking{Table: clause.Table{Raw: true}}`, "clause"))
		t.Run("変数の表", ruled(check, `clause.Locking{Table: clause.Table{Name: name}}`, "clause"))
	})
}

func Test_checker_onConflict(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		f, _ := c.literal(e, "OnConflict")
		c.onConflict(e, f, outboxOf(t, c))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制約の名前と、何もしない", ruled(check, `clause.OnConflict{OnConstraint: "x", DoNothing: true}`, ""))
		t.Run("列と、何もしない", ruled(check, `clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, ""))
		t.Run("制約の名前と更新", ruled(check, `clause.OnConflict{OnConstraint: "x", DoUpdates: clause.Assignments(map[string]any{"status": name})}`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象が無い", ruled(check, `clause.OnConflict{DoNothing: true}`, "clause"))
		t.Run("動作が無い", ruled(check, `clause.OnConflict{OnConstraint: "x"}`, "clause"))
		t.Run("対象が 2 つ", ruled(check, `clause.OnConflict{OnConstraint: "x", Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, "clause"))
		t.Run("動作が 2 つ", ruled(check, `clause.OnConflict{OnConstraint: "x", DoNothing: true, DoUpdates: clause.Set{}}`, "clause clause"))
		t.Run("空の列の並び", ruled(check, `clause.OnConflict{Columns: []clause.Column{}, DoNothing: true}`, "empty"))
		t.Run("空の制約の名前", ruled(check, `clause.OnConflict{OnConstraint: "", DoNothing: true}`, "clause"))
		t.Run("偽の DoNothing", ruled(check, `clause.OnConflict{OnConstraint: "x", DoNothing: false}`, "clause"))
		t.Run("定数でない DoNothing", ruled(check, `clause.OnConflict{OnConstraint: "x", DoNothing: name == ""}`, "clause"))
		t.Run("正しい形に足した UpdateAll", ruled(check, `clause.OnConflict{OnConstraint: "x", DoNothing: true, UpdateAll: true}`, "clause"))
	})
}

func Test_checker_columnNames(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.columnNames(e, outboxOf(t, c), 1) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の列", ruled(check, `[]clause.Column{{Name: "id"}, {Name: "status"}}`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空", ruled(check, `[]clause.Column{}`, "empty"))
		t.Run("変数", ruled(check, `name`, "clause"))
		t.Run("ほかの項目", ruled(check, `[]clause.Column{{Name: "id", Raw: true}}`, "clause"))
		t.Run("知らない列", ruled(check, `[]clause.Column{{Name: "price"}}`, "column"))
		t.Run("nil", ruled(check, `[]clause.Column(nil)`, "clause"))
	})
}

func Test_checker_returning(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.returning(callOf(t, e).Args, outboxOf(t, c)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ表のモデルと列", ruled(check, `o.Returning(row, "id", "attempts")`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポインタでない", ruled(check, `o.Returning(*row, "id")`, "value-type"))
		t.Run("別の表のモデル", ruled(check, `o.Returning(&model.Product{}, "id")`, "value-type"))
		t.Run("モデルでない値と変数の名前", ruled(check, `o.Returning(o, name)`, "position value-type column"))
	})
}

func Test_checker_named(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		assert.Nil(t, c.named(e, outboxOf(t, c)))
	}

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

		t.Run("知らない列", ruled(check, `"price"`, "column"))
		t.Run("変数", ruled(check, `name`, "column"))
	})
}

func Test_checker_doUpdates(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.doUpdates(e, outboxOf(t, c)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場に書いた代入", ruled(check, `clause.Assignments(map[string]any{"status": name})`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の Set", ruled(check, `clause.Set{}`, "clause"))
		t.Run("空の代入", ruled(check, `clause.Assignments(map[string]any{})`, "empty"))
		t.Run("列だけの代入", ruled(check, `clause.AssignmentColumns([]string{"id"})`, "clause"))
		t.Run("型の違う値", ruled(check, `clause.Assignments(map[string]any{"status": n})`, "value-type"))
		t.Run("nil の代入", ruled(check, `clause.Assignments(nil)`, "clause"))
		t.Run("列の無い Set", ruled(check, `clause.Set{{Value: 1}}`, "clause"))
		t.Run("Raw の列の Set", ruled(check, `clause.Set{{Column: clause.Column{Raw: true}, Value: 1}}`, "clause"))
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

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		kv := kvOf(t, e)
		c.update(kv.Key, kv.Value, outboxOf(t, c))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ型の値", ruled(check, `map[string]any{"status": name}`, ""))
		t.Run("型へ変換した定数", ruled(check, `map[string]any{"attempts": int32(1)}`, ""))
		t.Run("足し算", ruled(check, `map[string]any{"attempts": o.Attempts.Add(1)}`, ""))
		t.Run("DB の時刻", ruled(check, `map[string]any{"created_at": field.NewTime("", "").Now()}`, ""))
		t.Run("入れようとした行の列", ruled(check, `map[string]any{"attempts": clause.Column{Table: "excluded", Name: "attempts"}}`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型を書いていない数", ruled(check, `map[string]any{"attempts": 1}`, "value-type"))
		t.Run("型を書いていない文字列", ruled(check, `map[string]any{"status": "x"}`, "value-type"))
		t.Run("型の違う列", ruled(check, `map[string]any{"attempts": o.Status}`, "col-type"))
		t.Run("別の表の列", ruled(check, `map[string]any{"attempts": p.Quantity}`, "table"))
		t.Run("許していない式", ruled(check, `map[string]any{"attempts": o.Status.Lower()}`, "method"))
		t.Run("知らない列", ruled(check, `map[string]any{"price": int32(1)}`, "column"))
		t.Run("SQL の断片", ruled(check, `map[string]any{"attempts": gorm.Expr("1")}`, "value-type"))
		t.Run("入れようとした行の、型の違う列", ruled(check, `map[string]any{"attempts": clause.Column{Table: "excluded", Name: "status"}}`, "col-type"))
		t.Run("nil", ruled(check, `map[string]any{"attempts": nil}`, "nil"))
		t.Run("型の違う値", ruled(check, `map[string]any{"attempts": n}`, "value-type"))
		t.Run("表の無い列", ruled(check, `map[string]any{"attempts": clause.Column{Name: "x"}}`, "value-type"))
		t.Run("ほかの表の名前の列", ruled(check, `map[string]any{"attempts": clause.Column{Table: "o", Name: "attempts"}}`, "value-type"))
		t.Run("変数の列の名前", ruled(check, `map[string]any{name: int32(1)}`, "column"))
	})
}

func Test_checker_isUntyped(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) {
		if c.isUntyped(e) {
			c.report(e.Pos(), "untyped", "")
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数", ruled(check, `name`, ""))
		t.Run("型へ変換した定数", ruled(check, `int32(1)`, ""))
		t.Run("型の付いた定数", ruled(check, `time.Second`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数", ruled(check, `1`, "untyped"))
		t.Run("定数の式", ruled(check, `"a" + "b"`, "untyped"))
		t.Run("型の無い定数の名前", ruled(check, `math.MaxInt8`, "untyped"))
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
			c, es := newChecker(t, `clause.Column{Name: "x"}`, `clause.Column{Table: "o", Name: "x"}`, `clause.Column{Table: "excluded", Raw: true}`)
			for _, e := range es {
				assert.Nil(t, c.excludedColumn(e, outboxOf(t, c)))
			}
		})
	})
}
