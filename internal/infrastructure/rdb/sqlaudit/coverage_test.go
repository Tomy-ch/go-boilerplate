package sqlaudit

import (
	"path/filepath"
	"regexp"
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
					_, rest, found := strings.Cut(string(b), "\nfunc "+ref.Func+"(t *testing.T) {\n")
					require.True(t, found, c.ID)
					body, _, _ := strings.Cut(rest, "\n}\n")
					assert.Regexp(t, `(?m)^\s*t\.Run\(`+regexp.QuoteMeta(strconv.Quote(ref.Name))+`,`, body, c.ID)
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

		t.Run("同じ条件が 2 つあるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables([]Condition{audited, audited}, nil).checkConditions(), ErrInvalidSpec)
		})

		t.Run("見ている場所も理由も無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables([]Condition{audited, {ID: "C-2", Status: ConditionPartial}}, nil).checkConditions(), ErrInvalidSpec)
		})

		t.Run("ケースの側が挙げていないなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			unclaimed := Condition{ID: "C-2", Status: ConditionCovered, Audit: []string{"Q"}}
			require.ErrorIs(t, specWithTables([]Condition{audited, unclaimed}, nil).checkConditions(), ErrInvalidSpec)
		})

		t.Run("在りもしないケースを挙げるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			stray := Condition{ID: "C-2", Status: ConditionCovered, Audit: []string{"none"}}
			require.ErrorIs(t, specWithTables([]Condition{audited, stray}, nil).checkConditions(), ErrInvalidSpec)
		})

		t.Run("ケースが挙げた条件が表に無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables(nil, nil).checkConditions(), ErrInvalidSpec)
		})

		t.Run("ケースが挙げた条件に監査の印が無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			tested := Condition{ID: "C-1", Status: ConditionCovered, Tests: []TestRef{{File: "f"}}}
			require.ErrorIs(t, specWithTables([]Condition{tested}, nil).checkConditions(), ErrInvalidSpec)
		})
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

		t.Run("理由が無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables(nil, []ExcludedQueries{{Names: []string{"a"}}}).checkQueryNames(), ErrInvalidSpec)
		})

		t.Run("名前が空なら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables(nil, []ExcludedQueries{{Reason: "r", Names: []string{""}}}).checkQueryNames(), ErrInvalidSpec)
		})

		t.Run("同じ名前が 2 つあるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables(nil, []ExcludedQueries{{Reason: "r", Names: []string{"a", "a"}}}).checkQueryNames(), ErrInvalidSpec)
		})

		t.Run("別の理由にも同じ名前があるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			excluded := []ExcludedQueries{{Reason: "r", Names: []string{"a"}}, {Reason: "s", Names: []string{"a"}}}
			require.ErrorIs(t, specWithTables(nil, excluded).checkQueryNames(), ErrInvalidSpec)
		})

		t.Run("流す名前が対象外にもあるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, specWithTables(nil, []ExcludedQueries{{Reason: "r", Names: []string{"run"}}}).checkQueryNames(), ErrInvalidSpec)
		})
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

		t.Run("監査が見ているなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Condition{Status: ConditionCovered, Audit: []string{"Q"}}.explained())
		})

		t.Run("試験が見ているなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Condition{Status: ConditionCovered, Tests: refs}.explained())
		})

		t.Run("一部だけ見ていて、残りを書いてあるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Condition{Status: ConditionPartial, Tests: refs, Gap: "g"}.explained())
		})

		t.Run("決定が変わり、変わった事を書いてあるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Condition{Status: ConditionChanged, Tests: refs, Gap: "g"}.explained())
		})

		t.Run("対象外で、理由を書いてあるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Condition{Status: ConditionExcluded, Gap: "g"}.explained())
		})

		t.Run("見ているのに場所が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionCovered}.explained())
		})

		t.Run("見ているのに残りがあるなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionCovered, Tests: refs, Gap: "g"}.explained())
		})

		t.Run("一部だけなのに残りを書いていないなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionPartial, Tests: refs}.explained())
		})

		t.Run("一部だけなのに見ている場所が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionPartial, Gap: "g"}.explained())
		})

		t.Run("変わった事を書いていないなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionChanged, Tests: refs}.explained())
		})

		t.Run("決定が変わったのに見ている場所が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionChanged, Gap: "g"}.explained())
		})

		t.Run("対象外なのに理由が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionExcluded}.explained())
		})

		t.Run("対象外なのに見ている場所があるなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: ConditionExcluded, Tests: refs, Gap: "g"}.explained())
		})

		t.Run("知らない扱いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Condition{Status: "other", Tests: refs, Gap: "g"}.explained())
		})
	})
}
