package pgverify

import (
	"strings"
	"testing"

	"go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadExpectations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実物の期待値を読め、親と子の ID がすべてそろう", func(t *testing.T) {
			t.Parallel()
			b, err := fs.OS{}.ReadFile("../testdata/pg_expectations.json")
			require.NoError(t, err)
			exp, err := LoadExpectations(b)
			require.NoError(t, err)
			subs := 0
			for _, c := range exp.Cases {
				subs += len(c.SubCases)
			}
			assert.Len(t, exp.Cases, 42)
			assert.Equal(t, 169, subs)
		})

		t.Run("書き方ごとの採用の条件を、無しと有りで読み分ける", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			require.NotNil(t, exp.Cases[0].SubCases[0].Forms.Allowed["gen"])
			assert.Equal(t, "typecheck", *exp.Cases[0].SubCases[0].Forms.Allowed["gen"])
			assert.Nil(t, exp.Cases[1].SubCases[0].Forms.Allowed["none"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadExpectations([]byte("{"))
			require.ErrorContains(t, err, "failed to parse expectations")
		})

		t.Run("ケースが 1 件も無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadExpectations([]byte(`{"cases":[]}`))
			require.ErrorIs(t, err, ErrInvalidExpectations)
		})

		t.Run("ケースの中身が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadExpectations([]byte(strings.Replace(miniExpectations, `"track": "sql"`, `"track": "other"`, 1)))
			require.ErrorIs(t, err, ErrInvalidExpectations)
		})
	})
}

func TestExpectations_validateCase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正しいケースを通し、子の ID を記録する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			seen := map[string]bool{}
			require.NoError(t, exp.validateCase(exp.Cases[1], seen))
			assert.Equal(t, map[string]bool{"PG-R01/panic": true, "PG-R01/goexit": true}, seen)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない区分は失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			exp.Cases[0].Track = "other"
			require.ErrorContains(t, exp.validateCase(exp.Cases[0], map[string]bool{}), "unknown track")
		})

		t.Run("子が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			exp.Cases[0].SubCases = nil
			require.ErrorContains(t, exp.validateCase(exp.Cases[0], map[string]bool{}), "no sub cases")
		})

		t.Run("同じ ID が 2 回あれば失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			require.ErrorContains(t, exp.validateCase(exp.Cases[0], map[string]bool{"PG-A01/get": true}), "duplicate id")
		})

		t.Run("子の中身が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			exp.Cases[0].SubCases[0].Contract = nil
			require.ErrorIs(t, exp.validateCase(exp.Cases[0], map[string]bool{}), ErrInvalidExpectations)
		})
	})
}

func TestExpectations_validateSubCase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値と書き方と条件がそろっていれば通す", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			require.NoError(t, exp.validateSubCase("PG-A01/get", exp.Cases[0].SubCases[0]))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ID の形が違えば失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			require.ErrorContains(t, exp.validateSubCase("PG-A01/Get", exp.Cases[0].SubCases[0]), "invalid id")
		})

		t.Run("必須の値が 1 つも無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			sub := miniSpec(t).Cases[0].SubCases[0]
			sub.Contract = map[string]any{}
			require.ErrorContains(t, miniSpec(t).validateSubCase("PG-A01/get", sub), "empty contract or forms")
		})

		t.Run("許す書き方が 1 つも無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			sub := miniSpec(t).Cases[0].SubCases[0]
			sub.Forms.Allowed = nil
			require.ErrorContains(t, miniSpec(t).validateSubCase("PG-A01/get", sub), "empty contract or forms")
		})

		t.Run("定義の無い条件を指していれば失敗する", func(t *testing.T) {
			t.Parallel()
			exp := miniSpec(t)
			exp.FormConditions = nil
			require.ErrorContains(t, exp.validateSubCase("PG-A01/get", exp.Cases[0].SubCases[0]), "undefined condition")
		})
	})
}
