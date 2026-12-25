package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testDeclarations = `# comment
[check."a.yaml"]
paths = [
  ".github/workflows/a.yaml", # trailing
  # reason
  "**.go",
]

[check."b.yml"]
branches = ["develop", "production"]

[check."c.yaml"]
always = "every # change matters"
`

func mustParse(t *testing.T, body string) *declarations {
	t.Helper()
	decls, err := parseDeclarations(body)
	require.NoError(t, err)
	return decls
}

func Test_parseDeclarations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 種類の条件を宣言順に読む", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, testDeclarations)
			assert.Equal(t, []string{"a.yaml", "b.yml", "c.yaml"}, decls.names)
			assert.Equal(t, []string{".github/workflows/a.yaml", "**.go"}, decls.checks["a.yaml"].paths)
			assert.Equal(t, []string{"develop", "production"}, decls.checks["b.yml"].branches)
			assert.Equal(t, "every # change matters", decls.checks["c.yaml"].always)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の宣言を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("# only a comment\n")
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("同じ検査の節が 2 つあれば弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(testDeclarations + "[check.\"a.yaml\"]\nalways = \"x\"\n")
			require.ErrorIs(t, err, errDuplicate)
		})

		t.Run("節の外の値を行番号つきで弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("\nalways = \"x\"\n")
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "2 行目")
		})

		t.Run("形の違う見出しを弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("[check.\"a.toml\"]\nalways = \"x\"\n")
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("知らないキーを弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("[check.\"a.yaml\"]\ntypes = [\"edited\"]\n")
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "types")
			assert.Contains(t, err.Error(), "2 行目")
		})

		t.Run("閉じない配列を、始まりの行番号つきで弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("[check.\"a.yaml\"]\npaths = [\n  \"a\",\n\n[check.\"b.yaml\"]\nalways = \"x\"\n")
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "2 行目")
		})
	})
}

func Test_stripDeclarationComment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行末のコメントと前後の空白を落とす", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, `"a",`, stripDeclarationComment(`  "a", # note`))
			assert.Empty(t, stripDeclarationComment("  # note"))
		})

		t.Run("引用符の中の # は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, `always = "see #1"`, stripDeclarationComment(`always = "see #1" # note`))
		})
	})
}

func Test_joinArray(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じ括弧の行までを 1 つにつなぎ、その行番号を返す", func(t *testing.T) {
			t.Parallel()
			value, last := joinArray([]string{"paths = [", `  "a[1]", # note`, "]", "next"}, 0, "[")
			assert.Equal(t, `[ "a[1]", ]`, value)
			assert.Equal(t, 2, last)
		})

		t.Run("配列でない値はそのまま返す", func(t *testing.T) {
			t.Parallel()
			value, last := joinArray([]string{`always = "x"`, "next"}, 0, `"x"`)
			assert.Equal(t, `"x"`, value)
			assert.Equal(t, 0, last)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じないまま終わればそこまでを返す", func(t *testing.T) {
			t.Parallel()
			value, last := joinArray([]string{"paths = [", `  "a",`}, 0, "[")
			assert.Equal(t, `[ "a",`, value)
			assert.Equal(t, 1, last)
		})
	})
}

func Test_parseArray(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾のカンマの有無によらず読む", func(t *testing.T) {
			t.Parallel()
			items, ok := parseArray(`["a", "b"]`)
			require.True(t, ok)
			assert.Equal(t, []string{"a", "b"}, items)
			items, ok = parseArray(`[ "a", "b", ]`)
			require.True(t, ok)
			assert.Equal(t, []string{"a", "b"}, items)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の配列を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := parseArray("[]")
			assert.False(t, ok)
		})

		t.Run("開き括弧か閉じ括弧の無い値を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := parseArray(`"a"]`)
			assert.False(t, ok)
			_, ok = parseArray(`["a"`)
			assert.False(t, ok)
		})

		t.Run("区切りの無い要素と空の要素を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := parseArray(`["a" "b"]`)
			assert.False(t, ok)
			_, ok = parseArray(`["a",, "b"]`)
			assert.False(t, ok)
		})

		t.Run("引用符の無い要素を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := parseArray(`[a]`)
			assert.False(t, ok)
		})
	})
}

func Test_prCheck_assign(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーごとの欄へ載せる", func(t *testing.T) {
			t.Parallel()
			c := &prCheck{}
			require.NoError(t, c.assign("paths", `["a"]`))
			require.NoError(t, c.assign("branches", `["b"]`))
			require.NoError(t, c.assign("always", `"c"`))
			require.NoError(t, c.assign("removable", `"d"`))
			assert.Equal(t, &prCheck{
				paths: []string{"a"}, branches: []string{"b"}, always: "c", removable: "d",
			}, c)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("理由の無い always を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{}).assign("always", `" "`), errSyntax)
			require.ErrorIs(t, (&prCheck{}).assign("always", "true"), errSyntax)
		})

		t.Run("2 つ目の always を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{always: "x"}).assign("always", `"y"`), errDuplicate)
		})

		t.Run("知らないキーを弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{}).assign("path", `["a"]`), errSyntax)
		})
	})
}

func Test_assignReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符を外した理由を載せる", func(t *testing.T) {
			t.Parallel()
			got := ""
			require.NoError(t, assignReason(&got, "removable", `"撤去の対象"`))
			assert.Equal(t, "撤去の対象", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の理由をキーの名前つきで弾く", func(t *testing.T) {
			t.Parallel()
			got := ""
			err := assignReason(&got, "removable", `" "`)
			require.ErrorIs(t, err, errSyntax)
			require.ErrorContains(t, err, "removable")
		})

		t.Run("引用符の無い値を弾く", func(t *testing.T) {
			t.Parallel()
			got := ""
			require.ErrorIs(t, assignReason(&got, "removable", "true"), errSyntax)
		})

		t.Run("2 つ目の理由で上書きしない", func(t *testing.T) {
			t.Parallel()
			got := "先の理由"
			require.ErrorIs(t, assignReason(&got, "removable", `"後の理由"`), errDuplicate)
			assert.Equal(t, "先の理由", got)
		})
	})
}

func Test_assignList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた順のまま載せる", func(t *testing.T) {
			t.Parallel()
			var target []string
			require.NoError(t, assignList(&target, `["b", "a"]`))
			assert.Equal(t, []string{"b", "a"}, target)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既に値のあるキーを弾く", func(t *testing.T) {
			t.Parallel()
			target := []string{"a"}
			require.ErrorIs(t, assignList(&target, `["b"]`), errDuplicate)
		})

		t.Run("配列でない値を弾く", func(t *testing.T) {
			t.Parallel()
			var target []string
			require.ErrorIs(t, assignList(&target, `"a"`), errSyntax)
		})

		t.Run("同じ値の重複を弾く", func(t *testing.T) {
			t.Parallel()
			var target []string
			require.ErrorIs(t, assignList(&target, `["a", "a"]`), errDuplicate)
		})
	})
}

func Test_declarations_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件のそろった宣言を通す", func(t *testing.T) {
			t.Parallel()
			decls := &declarations{names: []string{"a.yaml"}, checks: map[string]*prCheck{"a.yaml": {always: "x"}}}
			assert.NoError(t, decls.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の無い宣言を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&declarations{}).validate(), errSyntax)
		})

		t.Run("不正な検査を名指しする", func(t *testing.T) {
			t.Parallel()
			decls := &declarations{
				names:  []string{"a.yaml", "b.yaml"},
				checks: map[string]*prCheck{"a.yaml": {always: "x"}, "b.yaml": {}},
			}
			err := decls.validate()
			require.ErrorIs(t, err, errCondition)
			assert.Contains(t, err.Error(), "b.yaml")
			assert.NotContains(t, err.Error(), "a.yaml")
		})
	})
}

func Test_prCheck_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("paths を照合できる形にする", func(t *testing.T) {
			t.Parallel()
			c := &prCheck{paths: []string{"docs/**"}, branches: []string{"develop"}}
			require.NoError(t, c.validate())
			assert.True(t, c.watched.matches("docs/a.md"))
			assert.False(t, c.watched.matches("go.mod"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の無い検査を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{}).validate(), errCondition)
		})

		t.Run("always と絞り込みの併記を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{always: "x", paths: []string{"a"}}).validate(), errCondition)
			require.ErrorIs(t, (&prCheck{always: "x", branches: []string{"a"}}).validate(), errCondition)
		})

		t.Run("解釈できない paths と branches を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{paths: []string{"!a"}}).validate(), errPattern)
			require.ErrorIs(t, (&prCheck{branches: []string{"!a"}}).validate(), errPattern)
		})
	})
}
