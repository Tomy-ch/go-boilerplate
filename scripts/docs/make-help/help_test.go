package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func source(content string) []makefileSource {
	return []makefileSource{{path: ".makefiles/sample.mk", content: content}}
}

func Test_renderHelp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出し 2 行から始める", func(t *testing.T) {
			t.Parallel()

			got := renderHelp(nil)
			assert.Equal(t, []string{"📦 Makeターゲット一覧", "-------------------------------------------"}, got.lines)
			assert.Empty(t, got.undocumented)
		})

		t.Run("複数ファイルを渡された順に連結する", func(t *testing.T) {
			t.Parallel()

			got := renderHelp([]makefileSource{
				{path: "b.mk", content: ".PHONY: b ## B"},
				{path: "a.mk", content: ".PHONY: a ## A"},
			})
			assert.Equal(t, []string{
				"🛠  b                        B",
				"🛠  a                        A",
			}, got.lines[2:])
		})

		t.Run("レシピ行とコメント行は一覧にも警告にも出さない", func(t *testing.T) {
			t.Parallel()

			got := renderHelp(source("\techo hi\n# ただのコメント"))
			assert.Len(t, got.lines, 2)
			assert.Empty(t, got.undocumented)
		})

		t.Run("説明が空の行は一覧に出し、警告には出さない", func(t *testing.T) {
			t.Parallel()

			got := renderHelp(source(".PHONY: blank ##"))
			assert.Equal(t, []string{"🛠  blank                    "}, got.lines[2:])
			assert.Empty(t, got.undocumented)
		})

		t.Run("説明コメントの無い宣言は一覧から外し、パスを添えて報告する", func(t *testing.T) {
			t.Parallel()

			got := renderHelp(source(".PHONY: hidden"))
			assert.Len(t, got.lines, 2)
			assert.Equal(t, []string{".makefiles/sample.mk: .PHONY: hidden"}, got.undocumented)
		})

		t.Run("報告する宣言は前後の空白と改行を落とす", func(t *testing.T) {
			t.Parallel()

			got := renderHelp(source(".PHONY: hidden  \r"))
			assert.Equal(t, []string{".makefiles/sample.mk: .PHONY: hidden"}, got.undocumented)
		})
	})
}

func Test_renderLine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カテゴリ行の前に空行を挟む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"", "📂 DB関連"}, renderLine("## DB関連"))
		})

		t.Run("ターゲット名を左詰めで揃え、説明を続ける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"🛠  serve                    開発サーバを起動する"}, renderLine(".PHONY: serve ## 開発サーバを起動する"))
		})

		t.Run("1 行に書いた複数のターゲットを全件出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"🛠  up                       起動と停止",
				"🛠  down                     起動と停止",
			}, renderLine(".PHONY: up  down ## 起動と停止"))
		})

		t.Run("桁幅を超えるターゲット名を切り詰めない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]string{"🛠  very-long-target-name-exceeding-the-column 説明"},
				renderLine(".PHONY: very-long-target-name-exceeding-the-column ## 説明"))
		})

		t.Run("説明の先頭の空白だけを落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"🛠  a                        説明  "}, renderLine(".PHONY: a ##   説明  "))
		})

		t.Run("宣言でない行は対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, renderLine("\techo hi"))
		})

		t.Run("ターゲット名の無い宣言は行を作らない", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, renderLine(".PHONY: ## 名前なし"))
		})

		t.Run("ターゲット側に # を含む宣言は対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, renderLine(".PHONY: d # e ## f"))
		})
	})
}

func Test_isMakefileSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拡張子が .mk のファイルを読む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isMakefileSource("lint.mk"))
		})

		t.Run("同じディレクトリの README は読まない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isMakefileSource("README.md"))
		})

		t.Run("mk を名前に含むだけのファイルは読まない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isMakefileSource("mk.txt"))
			assert.False(t, isMakefileSource("makefile"))
			assert.False(t, isMakefileSource("sample.dmk"))
		})
	})
}
