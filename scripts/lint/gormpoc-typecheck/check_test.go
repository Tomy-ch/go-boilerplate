package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var wantComment = regexp.MustCompile(`// want (.+)`)

func fixtureUnits(t *testing.T, name string) []*unit {
	t.Helper()
	units, err := loadUnits(fixtureList(t), fixtureRoot+name)
	require.NoError(t, err)
	return units
}

// requireWanted は、fixture の「// want 規則」と violations を、行と規則の組で、過不足なく比べます。
func requireWanted(t *testing.T, path string, violations []violation) {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // repo 内の見本
	require.NoError(t, err)
	want, got := []string{}, make([]string, 0, len(violations))
	for i, line := range strings.Split(string(b), "\n") {
		if m := wantComment.FindStringSubmatch(line); m != nil {
			for rule := range strings.FieldsSeq(m[1]) {
				want = append(want, fmt.Sprintf("%s:%d %s", filepath.Base(path), i+1, rule))
			}
		}
	}
	for _, v := range violations {
		got = append(got, fmt.Sprintf("%s:%d %s", v.File, v.Line, v.Rule))
	}
	require.NotEmpty(t, want)
	assert.ElementsMatch(t, want, got)
}

func Test_checkUnits(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正しい書き方の見本では、違反が無い", func(t *testing.T) {
			t.Parallel()
			got, err := checkUnits(fixtureUnits(t, "good"), queryPath, []string{"good.go"})
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("誤った書き方の見本では、期待した違反だけを行の順に返す", func(t *testing.T) {
			t.Parallel()
			got, err := checkUnits(fixtureUnits(t, "bad"), queryPath, []string{"bad.go"})
			require.NoError(t, err)
			requireWanted(t, "testdata/bad/bad.go", got)
			assert.True(t, slices.IsSortedFunc(got, func(a, b violation) int { return a.Line - b.Line }))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("調べるファイルの指定が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "good"), queryPath, nil)
			require.ErrorIs(t, err, errNoFiles)
		})

		t.Run("指定したファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "good"), queryPath, []string{"good.go", "none.go"})
			require.ErrorIs(t, err, errFileCount)
		})

		t.Run("同じファイルを 2 回指定すれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "good"), queryPath, []string{"good.go", "good.go"})
			require.ErrorIs(t, err, errFileCount)
		})

		t.Run("同じファイルが 2 回あれば失敗する", func(t *testing.T) {
			t.Parallel()
			units := fixtureUnits(t, "good")
			_, err := checkUnits(append(units, units...), queryPath, []string{"good.go"})
			require.ErrorIs(t, err, errFileCount)
		})

		t.Run("調べるファイルに操作が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "idle"), queryPath, []string{"idle.go"})
			require.ErrorIs(t, err, errNoOperation)
		})

		t.Run("対象の外の、外部のテストのファイルが DAO を使っていれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "idle")[1:], queryPath, []string{"idle.go"})
			require.ErrorIs(t, err, errOutside)
			require.ErrorContains(t, err, "external_test.go")
		})

		t.Run("対象の外の、内部のテストだけのファイルが DAO を使っていれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "outside"), queryPath, []string{"dao.go"})
			require.ErrorIs(t, err, errOutside)
		})

		t.Run("対象の外の、DAO を import しないファイルが DAO の値を使っていれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := checkUnits(fixtureUnits(t, "implicit"), queryPath, []string{"dao.go"})
			require.ErrorIs(t, err, errOutside)
			require.ErrorContains(t, err, "other.go")
		})
	})
}

func Test_usesQuery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO を使うファイルだけを真にする", func(t *testing.T) {
			t.Parallel()
			u := fixtureUnits(t, "outside")[0]
			for _, f := range u.files {
				assert.True(t, usesQuery(u, f, queryPath))
				assert.False(t, usesQuery(u, f, "no/such"))
			}
		})

		t.Run("DAO を import しないファイルも、DAO の値を使っていれば真にする", func(t *testing.T) {
			t.Parallel()
			u := fixtureUnits(t, "implicit")[0]
			require.Len(t, u.files, 2)
			other := u.files[1]
			require.Empty(t, other.Imports)
			assert.True(t, usesQuery(u, other, queryPath))
		})
	})
}

func Test_checkFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルの中の違反を返す", func(t *testing.T) {
			t.Parallel()
			u := fixtureUnits(t, "bad")[0]
			got, err := checkFile(u, u.files[0], queryPath)
			require.NoError(t, err)
			assert.NotEmpty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO を読めないか、操作が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			u := fixtureUnits(t, "idle")[0]
			_, err := checkFile(u, u.files[0], "no/such")
			require.ErrorIs(t, err, errNoQuery)
			_, err = checkFile(u, u.files[0], queryPath)
			require.ErrorIs(t, err, errNoOperation)
		})
	})
}

func Test_unit_touches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO の値と関数だけを真にし、影響した行の数は偽にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "q", "p.Name", "gen.Exists", "[]clause.Column{}", "gen.ResultInfo{}", "gen.ResultInfo{}.RowsAffected", "row.ID")
			got := verdicts(es, func(e ast.Expr) bool { return c.touches(e, genPath, clausePath, fieldPath, queryPath) })
			assert.Equal(t, []bool{true, true, true, true, false, false, false}, got)
		})
	})
}

func Test_unit_belongs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型引数、要素、鍵、組の中まで調べる", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "map[string]clause.Column{}", "map[clause.Table]int{}", "[]*clause.Column{}", "p.ID", "row", "name")
			got := verdicts(es, func(e ast.Expr) bool { return c.belongs(c.typeOf(e), []string{clausePath, "go-boilerplate/pkg/uuid"}) })
			assert.Equal(t, []bool{true, true, true, true, false, false}, got)
			pair := types.NewTuple(types.NewVar(0, nil, "", types.Typ[types.Int]), types.NewVar(0, nil, "", c.typeOf(es[0])))
			assert.True(t, c.belongs(pair, []string{clausePath}))
			assert.False(t, c.belongs(types.NewTuple(), []string{clausePath}))
			embedding := types.NewInterfaceType(nil, []types.Type{c.typeOf(es[2])})
			assert.True(t, c.belongs(embedding, []string{clausePath}))
			assert.False(t, c.belongs(types.NewInterfaceType(nil, nil), []string{clausePath}))
		})
	})
}

func Test_isResultInfo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gen.ResultInfo とそのポインタだけを真にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "gen.ResultInfo{}", "&gen.ResultInfo{}", "p", "1")
			got := verdicts(es, func(e ast.Expr) bool { return isResultInfo(c.typeOf(e)) })
			assert.Equal(t, []bool{true, true, false, false}, got)
		})
	})
}

func Test_unit_object(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前とセレクターが指すものを返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "(name)", "p.Name", "1")
			assert.Equal(t, "name", c.object(es[0]).Name())
			assert.Equal(t, "Name", c.object(es[1]).Name())
			assert.Nil(t, c.object(es[2]))
		})
	})
}

func Test_unit_function(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼ぶ関数を返し、関数の値なら nil を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "fmt.Sprint()", "func() int { return 1 }()", "string(name)")
			assert.Equal(t, "Sprint", c.function(callOf(t, es[0])).Name())
			assert.Nil(t, c.function(callOf(t, es[1])))
			assert.Nil(t, c.function(callOf(t, es[2])))
		})
	})
}

func Test_isIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定したパッケージの関数だけを真にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "fmt.Sprint()")
			fn := c.function(callOf(t, es[0]))
			assert.True(t, isIn(fn, "x", "fmt"))
			assert.False(t, isIn(fn, "x"))
			assert.False(t, isIn(nil, "fmt"))
		})
	})
}

func Test_unit_text(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の定数だけを読む", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `"a" + "b"`, "name", "1")
			got, ok := c.text(es[0])
			assert.True(t, ok)
			assert.Equal(t, "ab", got)
			for _, e := range es[1:] {
				_, ok := c.text(e)
				assert.False(t, ok)
			}
		})
	})
}

func Test_checker_report(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルの名前と行を付けて残す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name")
			c.report(es[0].Pos(), "rule", "message")
			line := strings.Count(snippetHead, "\n") + 1
			assert.Equal(t, []violation{{File: "snippet.go", Line: line, Rule: "rule", Message: "message"}}, c.violations)
		})
	})
}

func Test_checker_walk(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作の中の値まで調べ、正しければ何も残さない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Create(row)", "func() { x := query.Use(db); x.Outbox.WithContext(ctx).Delete() }")
			c.walkAll(es)
			assert.Empty(t, c.rules())
			assert.Equal(t, 2, c.operations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わらない操作と、操作の外の値を違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx)", "[]any{o}", "fmt.Sprint(p.ID, o.ID)")
			c.walkAll(es)
			assert.Equal(t, []string{ruleUnfinish, rulePosition, rulePosition, rulePosition}, c.rules())
		})
	})
}

func Test_checker_plain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO と関係の無い式の中へ進む", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "row.ID", "gen.ResultInfo{}.RowsAffected")
			assert.True(t, c.plain(es[0]))
			assert.False(t, c.plain(es[1]))
			assert.False(t, c.plain(es[2]))
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO の値と、*gorm.DB を直接使う形を違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p", "db.Error", "fmt.Sprint")
			for _, e := range es {
				assert.False(t, c.plain(e))
			}
			assert.Equal(t, []string{rulePosition, ruleGorm}, c.rules())
		})
	})
}

func Test_isGormDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gorm.DB だけを真にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "db", "row", "clause.Column{}")
			got := verdicts(es, func(e ast.Expr) bool {
				n, ok := deref(c.typeOf(e)).(*types.Named)
				require.True(t, ok)
				return isGormDB(n)
			})
			assert.Equal(t, []bool{true, false, false}, got)
		})
	})
}

func Test_unit_typeOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の無い式は、無効な型にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name")
			assert.Equal(t, types.Typ[types.String], c.typeOf(es[0]))
			assert.Equal(t, types.Typ[types.Invalid], c.typeOf(&ast.Ident{}))
		})
	})
}

func Test_checker_entry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入口の変数と別名を覚える", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			assert.Len(t, c.queries, 2)
			assert.Len(t, c.aliases, 6)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい変数へ 1 つずつ入れる形でなければ、入口にしない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t,
				"func() { q = query.Use(db) }", "func() { a, b := p.WithContext(ctx).Find(); _, _ = a, b }",
				"func() { x, q := query.Use(db), query.Use(db); _, _ = x, q }", "func() { x := q.Outbox; _ = x }",
				"func(q *query.Query) { x, q := query.Use(db), query.Use(db); _, _ = x, q }",
			)
			got := verdicts(es, func(e ast.Expr) bool {
				fn, ok := e.(*ast.FuncLit)
				require.True(t, ok)
				s, ok := fn.Body.List[0].(*ast.AssignStmt)
				require.True(t, ok)
				return c.entry(s)
			})
			assert.Equal(t, []bool{false, false, true, false, false}, got)
			assert.False(t, c.entry(&ast.AssignStmt{Tok: token.DEFINE, Lhs: []ast.Expr{&ast.BasicLit{}}, Rhs: []ast.Expr{&ast.BasicLit{}}}))
		})
	})
}

func Test_checker_source(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("query.Use では表を返さず、別名では元の表を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "query.Use(db)", `q.Outbox.As("x")`)
			got, ok := c.source(es[0])
			assert.True(t, ok)
			assert.Zero(t, got)
			got, ok = c.source(es[1])
			assert.True(t, ok)
			assert.Equal(t, alias{table: outboxOf(t, c), name: "x"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの形を入口にしない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "query.Use(db, nil)", `query.Use(db).Outbox.As("x")`, "p.WithContext(ctx)", "fmt.Sprint(1)",
				`p.As("x")`, "q.Product.As(name)", `q.Product.As("")`)
			for _, e := range es {
				_, ok := c.source(e)
				assert.False(t, ok, types.ExprString(e))
			}
		})
	})
}

func Test_checker_tableRef(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名と、入口からの直接の参照だけを表とする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o", "q.Outbox", "query.Use(db).Outbox", "row", "1")
			got := verdicts(es, func(e ast.Expr) bool { return c.tableRef(e) == outboxOf(t, c) })
			assert.Equal(t, []bool{true, true, false, false, false}, got)
		})
	})
}

func Test_checker_columnRef(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表からの直接の参照だけを列とする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.Status", "q.Outbox.Status", "query.Use(db).Outbox.Status", "o", "row.Status")
			want := outboxOf(t, c).columns["status"]
			got := verdicts(es, func(e ast.Expr) bool { return c.columnRef(e) == want })
			assert.Equal(t, []bool{true, true, false, false, false}, got)
		})
	})
}
