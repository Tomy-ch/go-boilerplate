package sqlaudit

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSpec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定した期待値を読める", func(t *testing.T) {
			t.Parallel()
			spec := loadExpectations(t)
			var product []string
			for _, c := range spec.Cases {
				if c.Product {
					product = append(product, c.ID)
				}
			}
			assert.Equal(t, []string{"Q01", "Q02", "Q03", "Q04", "Q05", "Q06", "Q07", "Q08", "Q09", "Q10", "Q11", "Q12"}, product)
			assert.Len(t, spec.Cases, 27+len(product))
			assert.ElementsMatch(t, []string{"go", "pgx", "otelpgx", "postgresql", "gorm", "gen"}, slices.Collect(maps.Keys(spec.FixedVersions)))
			assert.NotContains(t, slices.Collect(maps.Values(spec.FixedVersions)), "")
			assert.NotEmpty(t, spec.RequiredObservers)
			assert.NotEmpty(t, spec.Limits)
			for _, f := range spec.LibraryFacts {
				assert.NotEmpty(t, f.Version, f.ID)
				assert.Contains(t, []string{"confirmed", "unverified"}, f.Status, f.ID)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, in := range map[string]string{
			"JSON でない":   `{`,
			"知らない項目がある":  `{"cases": [{"id": "A", "subCases": [{"id": "m", "decisionTypo": "none"}]}]}`,
			"製品の文に名前が無い": `{"shapes": {"s": "x"}, "cases": [{"id": "A", "product": true, "subCases": [{"id": "m", "ops": [{"shape": "s", "parentName": "p"}]}]}]}`,
			"表に無い条件を挙げる": `{"cases": [{"id": "A", "p1": ["C"], "subCases": [{"id": "m"}]}]}`,
			"対象外の理由が無い":  `{"cases": [{"id": "A", "subCases": [{"id": "m"}]}], "excludedQueryNames": [{"names": ["a"]}]}`,
			"文の名前が一覧に無い": `{"cases": [{"id": "A", "subCases": [{"id": "m", "ops": [{"opSeq": 1, "op": "query", "shape": "none"}]}]}]}`,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				_, err := LoadSpec([]byte(in))
				require.ErrorIs(t, err, ErrInvalidSpec)
			})
		}
	})
}

func TestSpec_checkCases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間の名前がケースの中で重ならなければ通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, Spec{Cases: []CaseSpec{
				{ID: "A", SubCases: []SubCaseSpec{{ID: "m"}, {ID: "n"}}}, {ID: "B", SubCases: []SubCaseSpec{{ID: "m"}}},
			}}.checkCases())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ケースが無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, Spec{Cases: nil}.checkCases(), ErrInvalidSpec)
		})

		t.Run("区間の無いケースがあるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, Spec{Cases: []CaseSpec{{ID: "A"}}}.checkCases(), ErrInvalidSpec)
		})

		t.Run("同じ区間が 2 つあるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, Spec{Cases: []CaseSpec{{ID: "A", SubCases: []SubCaseSpec{{ID: "m"}, {ID: "m"}}}}}.checkCases(), ErrInvalidSpec)
		})

		t.Run("製品の区間に操作が無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, Spec{Cases: []CaseSpec{{ID: "A", Product: true, SubCases: []SubCaseSpec{{ID: "m"}}}}}.checkCases(), ErrInvalidSpec)
		})
	})
}

func TestSpec_checkOperations(t *testing.T) {
	t.Parallel()
	spec := Spec{Shapes: map[string]string{"s": "SELECT 1"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧に在る文で、名前の有無がケースの種類に合えば通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, spec.checkOperations([]OpSpec{{Shape: "s"}}, false))
			require.NoError(t, spec.checkOperations([]OpSpec{{Shape: "s", ParentName: "p", QueryName: "q"}}, true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文が一覧に無いなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, spec.checkOperations([]OpSpec{{Shape: "s"}, {Shape: "none"}}, false), ErrInvalidSpec)
		})

		t.Run("製品でない操作に親の名前があるなら ErrInvalidSpec を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, spec.checkOperations([]OpSpec{{Shape: "s"}, {Shape: "s", ParentName: "p"}}, false), ErrInvalidSpec)
		})
	})
}

func TestSpec_knowsShapes(t *testing.T) {
	t.Parallel()
	spec := Spec{Shapes: map[string]string{"known": "SELECT 1"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Batch の本体には文の名前が無くてよい", func(t *testing.T) {
			t.Parallel()
			assert.True(t, spec.knowsShapes(OpSpec{Op: opBatch, Batch: []BatchSpec{{Shape: "known"}}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, op := range map[string]OpSpec{
			"操作の文":       {Shape: "none"},
			"文の名前が空":     {Op: "query"},
			"準備の文":       {Shape: "known", PrepareShape: "none"},
			"Batch の中の文": {Op: opBatch, Batch: []BatchSpec{{Shape: "none"}}},
		} {
			t.Run(name+"が一覧に無ければ偽", func(t *testing.T) {
				t.Parallel()
				assert.False(t, spec.knowsShapes(op))
			})
		}
	})
}

func TestOpSpec_namedFor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品の文には query_name と親の名前を、tx の制御には親の名前だけを求める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, OpSpec{Shape: "s", QueryName: "q", ParentName: "p"}.namedFor(true))
			assert.True(t, OpSpec{Shape: "commit", ParentName: "p"}.namedFor(true))
			assert.True(t, OpSpec{Shape: "s"}.namedFor(false))
		})

		t.Run("製品の文に query_name が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, OpSpec{Shape: "s", ParentName: "p"}.namedFor(true))
		})

		t.Run("製品の文に親の名前が無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, OpSpec{Shape: "s", QueryName: "q"}.namedFor(true))
		})

		t.Run("tx の制御に query_name があるなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, OpSpec{Shape: "begin", QueryName: "q", ParentName: "p"}.namedFor(true))
		})

		t.Run("製品でない文に query_name があるなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, OpSpec{Shape: "s", QueryName: "q"}.namedFor(false))
		})
	})
}

func Test_recordID(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りを挟むので、別の組が同じ ID にならない", func(t *testing.T) {
			t.Parallel()
			assert.NotEqual(t, recordID("A1", "1"), recordID("A", "11"))
		})
	})
}

func Test_decodeRecord(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた記録をそのまま読み戻す", func(t *testing.T) {
			t.Parallel()
			b, err := json.Marshal(txRecord())
			require.NoError(t, err)
			got, err := decodeRecord(b)
			require.NoError(t, err)
			assert.Equal(t, txRecord(), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない項目があれば読まない", func(t *testing.T) {
			t.Parallel()
			_, err := decodeRecord([]byte(`{"caseId": "T1", "args": ["x"]}`))
			require.Error(t, err)
		})
	})
}

func Test_decodeStrict(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子の中の知らない項目も拒む", func(t *testing.T) {
			t.Parallel()
			var r Record
			require.Error(t, decodeStrict([]byte(`{"events": [{"kind": "call", "args": 1}]}`), &r))
		})

		for name, rest := range map[string]string{"別の値": "{}", "壊れたデータ": "}", "途中で切れた値": "{"} {
			t.Run("値の後ろに"+name+"が続けば拒み、空白だけなら読む", func(t *testing.T) {
				t.Parallel()
				var r Record
				require.NoError(t, decodeStrict([]byte("{} \n"), &r))
				require.ErrorIs(t, decodeStrict([]byte("{}"+rest), &r), errTrailingData)
			})
		}
	})
}
