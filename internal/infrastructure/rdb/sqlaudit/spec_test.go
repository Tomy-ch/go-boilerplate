package sqlaudit

import (
	"encoding/json"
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
			assert.Len(t, spec.Cases, 27)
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
			"JSON でない":    `{`,
			"ケースが無い":      `{"cases": []}`,
			"知らない項目がある":   `{"cases": [{"id": "A", "subCases": [{"id": "m", "decisionTypo": "none"}]}]}`,
			"同じ区間が 2 つある": `{"cases": [{"id": "A", "subCases": [{"id": "m"}, {"id": "m"}]}]}`,
			"文の名前が一覧に無い":  `{"cases": [{"id": "A", "subCases": [{"id": "m", "ops": [{"opSeq": 1, "op": "query", "shape": "none"}]}]}]}`,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				_, err := LoadSpec([]byte(in))
				require.ErrorIs(t, err, ErrInvalidSpec)
			})
		}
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
