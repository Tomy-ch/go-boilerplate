package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func objectOf(t *testing.T, body string) object {
	t.Helper()

	var o object
	require.NoError(t, json.Unmarshal([]byte(body), &o))

	return o
}

func Test_object_decode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("大文字と小文字だけが違うキーは読まない", func(t *testing.T) {
			t.Parallel()

			var got string

			require.NoError(t, objectOf(t, `{"type": "a", "TYPE": "b"}`).decode("type", &got))
			assert.Equal(t, "a", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			var got string
			err := objectOf(t, `{"TYPE": "b"}`).decode("type", &got)

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "type がありません")
		})

		t.Run("値が null なら失敗する", func(t *testing.T) {
			t.Parallel()

			var got string

			require.ErrorIs(t, objectOf(t, `{"type": null}`).decode("type", &got), errRulesetShape)
		})

		t.Run("値の型が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			var got string
			err := objectOf(t, `{"type": 1}`).decode("type", &got)

			var mismatch *json.UnmarshalTypeError
			require.ErrorAs(t, err, &mismatch)
			require.ErrorContains(t, err, "parse type")
		})
	})
}

func Test_parseContexts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての ruleset から必須の検査だけを、重複を除いて集める", func(t *testing.T) {
			t.Parallel()

			got, err := parseContexts([]byte(`[
				{"rules": [{"type": "deletion"}, {"type": "required_status_checks",
					"parameters": {"required_status_checks": [{"context": "b"}, {"context": "a"}]}}]},
				{"rules": [{"type": "required_status_checks",
					"parameters": {"required_status_checks": [{"context": "b"}, {"context": "c"}]}}]}
			]`))

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b", "c"}, got)
		})

		t.Run("必須の検査が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := parseContexts([]byte(`[{"rules": []}]`))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseContexts([]byte("["))

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
		})

		t.Run("rules の無い ruleset を、必須の検査が無いものと見なさず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseContexts([]byte(`[{"rules": []}, {"name": "x"}]`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "[1]: rules がありません")
		})

		t.Run("ルールが null なら、読み飛ばさず場所を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseContexts([]byte(`[{"rules": [{"type": "deletion"}, null]}]`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "[0].rules[1]: type がありません")
		})
	})
}

func Test_contextsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須の検査の名前を書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			got, err := contextsOf(objectOf(t, `{"type": "required_status_checks",
				"parameters": {"required_status_checks": [{"context": "b"}, {"context": "a"}]}}`))

			require.NoError(t, err)
			assert.Equal(t, []string{"b", "a"}, got)
		})

		t.Run("ほかの種類のルールなら空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := contextsOf(objectOf(t, `{"type": "deletion"}`))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("type が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contextsOf(object{})

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "type がありません")
		})

		t.Run("parameters が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contextsOf(objectOf(t, `{"type": "required_status_checks"}`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "parameters がありません")
		})

		t.Run("検査の一覧が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contextsOf(objectOf(t, `{"type": "required_status_checks", "parameters": {}}`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "required_status_checks がありません")
		})

		t.Run("検査の名前が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contextsOf(objectOf(t, `{"type": "required_status_checks", "parameters": {"required_status_checks": [{}]}}`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "context がありません")
		})

		t.Run("検査の名前が空なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contextsOf(objectOf(t, `{"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": ""}]}}`))

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, "context が空です")
		})
	})
}
