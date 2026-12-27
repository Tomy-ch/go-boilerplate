package txpoc_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// violationLines は、file に付いた違反を「行:規則」に並べます。
func violationLines(res checkResult, file string) []string {
	var out []string
	for _, v := range res.Violations {
		if v.File == file {
			out = append(out, strconv.Itoa(v.Line)+":"+v.Rule)
		}
	}
	slices.Sort(out)
	return out
}

// violatedFunctions は、見本の file の関数の名前を、違反が付いたものと、付かなかったものに分けます。
func violatedFunctions(t *testing.T, res checkResult, file string) ([]string, []string) {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile(filepath.Join(pgNegatives, "search", file))
	require.NoError(t, err)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, b, parser.SkipObjectResolution)
	require.NoError(t, err)
	var found, passed []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		first, last := fset.Position(fn.Pos()).Line, fset.Position(fn.End()).Line
		if slices.ContainsFunc(res.Violations, func(v checkViolation) bool {
			return v.File == file && first <= v.Line && v.Line <= last
		}) {
			found = append(found, fn.Name.Name)
		} else {
			passed = append(passed, fn.Name.Name)
		}
	}
	return found, passed
}

func TestPgPoCSearchCheck(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試作の検索は合格し、その結果を渡した全体の検査も合格する", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "pgsearch.json")
			assert.True(t, res.Passed)
			assert.Equal(t, 1, res.Files)
			assert.True(t, readCheck(t, "dao-files.json").Passed)
		})

		t.Run("正しい見本には違反が付かず、見落とす書き方は決めた 1 つだけになる", func(t *testing.T) {
			t.Parallel()
			want, res := loadSearch(t).Check, readCheck(t, "search-samples.json")
			require.Empty(t, res.ScopeError)
			found, passed := violatedFunctions(t, res, "good.go")
			assert.Empty(t, found)
			assert.Subset(t, passed, want.Good)
			found, passed = violatedFunctions(t, res, "miss_condition.go")
			assert.Empty(t, found)
			require.Len(t, want.Missed, 1)
			assert.Contains(t, passed, want.Missed[0].Function)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き間違いの見本は、決めた行と規則で見つかる", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "search-samples.json")
			var got []string
			for _, file := range []string{"bad_part.go", "bad_operation.go", "bad_unjoined.go", "bad_condition.go"} {
				assert.Equal(t, wantedRules(t, filepath.Join(pgNegatives, "search", file)), violationLines(res, file), file)
				found, _ := violatedFunctions(t, res, file)
				got = append(got, found...)
			}
			assert.Subset(t, got, loadSearch(t).Check.Found)
		})

		t.Run("今の見本には、検索の書き方を許しても同じ違反が付く", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "check-search.json")
			require.NotEmpty(t, res.Violations)
			assert.Equal(t, loadSearch(t).Check.ExistingSamples.Files, res.Files)
			assert.Equal(t, readCheck(t, "check.json"), res)
		})

		t.Run("合格していないパッケージを除いた検査は、範囲のエラーで終わる", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "also-not-passed.json")
			assert.False(t, res.Passed)
			assert.NotEmpty(t, res.ScopeError)
			assert.Empty(t, res.Violations)
		})

		t.Run("検索のパッケージを除かずに調べると、範囲のエラーで終わる", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "also-missing.json")
			assert.False(t, res.Passed)
			assert.Contains(t, res.ScopeError, "pgsearch")
		})
	})
}
