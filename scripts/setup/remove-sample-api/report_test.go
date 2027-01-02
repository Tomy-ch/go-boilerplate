package main

import (
	"regexp"
	"strings"
	"testing"

	"go-boilerplate/scripts/setup/lib/markertree"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// step は、レシピの 1 行が走らせるコマンドを返す。definitions は、変数を定義する makefile の本文。
func step(t *testing.T, definitions, line string) string {
	t.Helper()

	matched := regexp.MustCompile(`^\t\t\$\((MAKE|SETUP_\w+)\)(.*) && \\$`).FindStringSubmatch(line)
	require.NotNil(t, matched, line)

	if matched[1] == "MAKE" {
		return "make" + matched[2]
	}

	_, definition, found := strings.Cut("\n"+definitions, "\n"+matched[1]+" = ")
	require.True(t, found, matched[1])

	command, _, _ := strings.Cut(definition, "\n")

	return command + matched[2]
}

func Test_remainingSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make のターゲットが撤去の後に走らせる手順と、内容も順も同じ", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			definitions := read(t, root, ".makefiles/setup/tools.mk")

			_, recipe, found := strings.Cut(read(t, root, ".makefiles/github/operation/setup-repository.mk"), "\n"+removeTarget+":\n")
			require.True(t, found)
			_, recipe, found = strings.Cut(recipe, "\telse \\\n")
			require.True(t, found)
			recipe, _, found = strings.Cut(recipe, "\n\tfi\n")
			require.True(t, found)

			var steps []string

			for line := range strings.SplitSeq(recipe, "\n") {
				if !strings.HasPrefix(line, "\t\techo ") {
					steps = append(steps, step(t, definitions, line))
				}
			}

			assert.Equal(t, steps, remainingSteps)
		})
	})
}

func Test_describeStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象のルートを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "🧹 台帳に登録したサンプルの削除を開始します。\n   ルート: /r\n", describeStart("/r", false))
		})

		t.Run("dry-run であることを示す", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, describeStart("/r", true), "   モード: dry-run（ファイルは変更しません）\n")
		})
	})
}

func Test_describeRemoval(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したもの、印、宣言の順に並べる", func(t *testing.T) {
			t.Parallel()

			got := describeRemoval(removal{stripped: []markertree.File{{Path: "a.go", Removed: 2}}, undeclared: []string{"c.json"}}, false)

			assert.Regexp(t, `(?s)削除完了: 0 パス.*マーカー除去完了: 1 ファイル\n  - a.go \(2 行\).*宣言の除去完了: 1 ファイル\n  - c.json\n$`, got)
		})

		t.Run("dry-run では、まだ消していないことが分かる見出しにする", func(t *testing.T) {
			t.Parallel()

			got := describeRemoval(removal{undeclared: []string{"c.json"}}, true)

			assert.Contains(t, got, "【Dry Run】削除対象: 0 パス")
			assert.Contains(t, got, "【Dry Run】マーカー除去対象: 0 ファイル")
			assert.Contains(t, got, "【Dry Run】宣言の除去対象: 1 ファイル")
			assert.NotContains(t, got, "完了")
		})
	})
}

func Test_describeDeleted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドメインごとに分け、無かったものは別に並べる", func(t *testing.T) {
			t.Parallel()

			got := describeDeleted("削除完了", []string{"internal/domain/cart", "internal/domain/user"})

			assert.Contains(t, got, "\n削除完了: 2 パス\n\n[user] サンプル User API（フルスタック）\n  - internal/domain/user\n\n[cart] ")
			assert.NotContains(t, got, "[order]")
			assert.Regexp(t, `既に存在しない（スキップ）: \d+ パス\n  - internal/usecase/user\n`, got)
		})

		t.Run("すべて在ったなら、無かったものの見出しを出さない", func(t *testing.T) {
			t.Parallel()

			assert.NotContains(t, describeDeleted("削除完了", registeredPaths()), "既に存在しない")
		})
	})
}

func Test_describeStripped(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルごとの行数を出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\n除去: 1 ファイル\n  - a (3 行)\n", describeStripped("除去", []markertree.File{{Path: "a", Removed: 3}}))
		})
	})
}

func Test_describeUndeclared(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変えたファイルが無ければ、何も出さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, describeUndeclared("宣言", removal{}, false))
		})

		t.Run("dry-run では、印の一覧に出たファイルを重ねて出さない", func(t *testing.T) {
			t.Parallel()

			result := removal{stripped: []markertree.File{{Path: "a"}}, undeclared: []string{"a", "b"}}

			assert.Equal(t, "\n宣言: 1 ファイル\n  - b\n", describeUndeclared("宣言", result, true))
			assert.Equal(t, "\n宣言: 2 ファイル\n  - a\n  - b\n", describeUndeclared("宣言", result, false))
		})
	})
}

func Test_describeRenumbered(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のパスと、新しい名前を並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\n詰め直し: 1 ファイル\n  - m/3_a.sql -> 2_a.sql\n",
				describeRenumbered("詰め直し", []renumbering{{From: "m/3_a.sql", To: "m/2_a.sql"}}))
		})

		t.Run("無ければ、何も出さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, describeRenumbered("詰め直し", nil))
		})
	})
}

func Test_describeDryRunEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次に打つものを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\n次の手順:\n  実削除: `make setup-remove-sample-api`（再生成・整形・検証まで続けて実行します）\n", describeDryRunEnd())
		})
	})
}

func Test_describeEmptied(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したディレクトリを並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\n🧹 空になったディレクトリを取り除きました: 1 件\n  - a/b\n", describeEmptied([]string{"a/b"}))
		})

		t.Run("無ければ、何も出さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, describeEmptied(nil))
		})
	})
}

func Test_describeShared(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消した共有の部品を示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "🧹 初期化ツールは既に消えているため、setup/lib も撤去しました。\n", describeShared([]string{"scripts/setup/lib"}))
		})

		t.Run("無ければ、何も出さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, describeShared(nil))
		})
	})
}

func Test_describeEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続けて打つものを示す", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, describeEnd(), "✅ 削除とマーカー除去が完了しました。")
			assert.Contains(t, describeEnd(), bullets(remainingSteps))
		})
	})
}

func Test_bullets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行に 1 件ずつ並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  - a\n  - b\n", bullets([]string{"a", "b"}))
		})
	})
}
