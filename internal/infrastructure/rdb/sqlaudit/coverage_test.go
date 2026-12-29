package sqlaudit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const moduleRoot = "../../../.."

func conditionIDs() []string {
	return strings.Fields(`
		B-01 B-02 B-03 B-04 B-05 B-06 B-07 B-08 B-09 B-10 B-11 B-12 B-13 B-14 B-15 B-16 N-01 N-02 N-03
		R-01 R-02 R-03 R-04 R-05a R-05b R-05c R-06 R-07 U-01 U-02 U-03 U-04 U-05 U-06 U-07 U-08
		C-0a C-0b C-0c C-1 C-2 C-3a1 C-3a2 C-3b C-3c2 C-4a C-4b C-6 P-01 P-02 P-03 P-04 P-05 P-06 P-07
		I-01 I-02 I-03 I-04 I-05 I-06 I-07 L-01 L-02 A-01 A-02 A-03 A-04 A-05`)
}

func specWithTables(conditions []Condition, excluded []ExcludedQueries) Spec {
	return Spec{
		Cases: []CaseSpec{{ID: "Q", P1: []string{"C-1"}, Product: true, SubCases: []SubCaseSpec{
			{ID: "m", Ops: []OpSpec{{ParentName: "layer", QueryName: "run"}, {ParentName: "layer", QueryName: "run"}}},
		}}},
		P1: conditions, ExcludedQueries: excluded,
	}
}

func TestSpec_checkConditions(t *testing.T) {
	t.Parallel()
	audited := Condition{ID: "C-1", Status: ConditionCovered, Audit: []string{"Q"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定した期待値は、決めた 69 個の条件をすべて 1 回ずつ持つ", func(t *testing.T) {
			t.Parallel()
			spec := loadExpectations(t)
			ids := make([]string, 0, len(spec.P1))
			for _, c := range spec.P1 {
				ids = append(ids, c.ID)
			}
			require.Len(t, ids, 69)
			assert.ElementsMatch(t, conditionIDs(), ids)
		})

		t.Run("表が挙げる試験は、そのファイルに在る", func(t *testing.T) {
			t.Parallel()
			for _, c := range loadExpectations(t).P1 {
				for _, ref := range c.Tests {
					b, err := pkgfs.OS{}.ReadFile(filepath.Join(moduleRoot, ref.File))
					require.NoError(t, err, c.ID)
					_, body, found := strings.Cut(string(b), "func "+ref.Func+"(t *testing.T)")
					require.True(t, found, c.ID)
					assert.Contains(t, body, strconv.Quote(ref.Name), c.ID)
				}
			}
		})

		t.Run("表とケースが同じ組を挙げていれば通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, specWithTables([]Condition{audited}, nil).checkConditions())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, conditions := range map[string][]Condition{
			"同じ条件が 2 つある":       {audited, audited},
			"見ている場所も理由も無い":      {audited, {ID: "C-2", Status: ConditionPartial}},
			"ケースの側が挙げていない":      {audited, {ID: "C-2", Status: ConditionCovered, Audit: []string{"Q"}}},
			"在りもしないケースを挙げる":     {audited, {ID: "C-2", Status: ConditionCovered, Audit: []string{"none"}}},
			"ケースが挙げた条件が表に無い":    {},
			"ケースが挙げた条件に監査の印が無い": {{ID: "C-1", Status: ConditionCovered, Tests: []TestRef{{File: "f"}}}},
		} {
			t.Run(name+"なら ErrInvalidSpec を返す", func(t *testing.T) {
				t.Parallel()
				require.ErrorIs(t, specWithTables(conditions, nil).checkConditions(), ErrInvalidSpec)
			})
		}
	})
}

func TestSpec_checkQueryNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("流す名前と重ならない、理由のある名前なら通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, specWithTables(nil, []ExcludedQueries{{Reason: "r", Names: []string{"a", "b"}}}).checkQueryNames())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, excluded := range map[string]ExcludedQueries{
			"理由が無い":        {Names: []string{"a"}},
			"名前が空":         {Reason: "r", Names: []string{""}},
			"同じ名前が 2 つある":  {Reason: "r", Names: []string{"a", "a"}},
			"流す名前が対象外にもある": {Reason: "r", Names: []string{"run"}},
		} {
			t.Run(name+"なら ErrInvalidSpec を返す", func(t *testing.T) {
				t.Parallel()
				require.ErrorIs(t, specWithTables(nil, []ExcludedQueries{excluded}).checkQueryNames(), ErrInvalidSpec)
			})
		}
	})
}

func TestSpec_observedQueryNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何度流す名前も 1 つにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"run"}, specWithTables(nil, nil).observedQueryNames())
		})
	})
}

func TestCondition_explained(t *testing.T) {
	t.Parallel()
	refs := []TestRef{{File: "f"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for name, c := range map[string]Condition{
			"監査が見ている":            {Status: ConditionCovered, Audit: []string{"Q"}},
			"試験が見ている":            {Status: ConditionCovered, Tests: refs},
			"一部だけ見ていて、残りを書いてある":  {Status: ConditionPartial, Tests: refs, Gap: "g"},
			"決定が変わり、変わった事を書いてある": {Status: ConditionChanged, Tests: refs, Gap: "g"},
			"対象外で、理由を書いてある":      {Status: ConditionExcluded, Gap: "g"},
		} {
			t.Run(name+"なら真", func(t *testing.T) {
				t.Parallel()
				assert.True(t, c.explained())
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, c := range map[string]Condition{
			"見ているのに場所が無い":      {Status: ConditionCovered},
			"見ているのに残りがある":      {Status: ConditionCovered, Tests: refs, Gap: "g"},
			"一部だけなのに残りを書いていない": {Status: ConditionPartial, Tests: refs},
			"変わった事を書いていない":     {Status: ConditionChanged, Tests: refs},
			"対象外なのに理由が無い":      {Status: ConditionExcluded},
			"対象外なのに見ている場所がある":  {Status: ConditionExcluded, Tests: refs, Gap: "g"},
			"知らない扱い":           {Status: "other", Tests: refs, Gap: "g"},
		} {
			t.Run(name+"なら偽", func(t *testing.T) {
				t.Parallel()
				assert.False(t, c.explained())
			})
		}
	})
}

// sample-api:begin
func sourceQueryNames(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	root := filepath.Join(moduleRoot, "internal")
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasSuffix(d.Name(), "fixture") || strings.HasSuffix(filepath.ToSlash(path), "daoexpr/internal/sample")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !callsWithQueryName(call) {
				return true
			}
			literal, ok := call.Args[1].(*ast.BasicLit)
			if assert.True(t, ok && literal.Kind == token.STRING, path) {
				name, err := strconv.Unquote(literal.Value)
				assert.NoError(t, err, path)
				names[name] = true
			}
			return true
		})
		return nil
	}))
	return names
}

func callsWithQueryName(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "WithQueryName" && len(call.Args) == 2
}

func Test_queryNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品が付ける query_name は、監査で流すか、対象外の理由がある", func(t *testing.T) {
			t.Parallel()
			spec := loadExpectations(t)
			listed := map[string]bool{}
			for _, name := range spec.observedQueryNames() {
				listed[name] = true
			}
			for _, e := range spec.ExcludedQueries {
				for _, name := range e.Names {
					listed[name] = true
				}
			}
			assert.Equal(t, sourceQueryNames(t), listed)
		})
	})
}

// sample-api:end
