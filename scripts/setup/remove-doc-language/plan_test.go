package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/setup/lib/markers"
)

// 印の行。撤去の基準値がこのファイルを数えないように、文字列をつないで作る。
const (
	pairBegin = "<!-- " + pairMarker + ":begin -->\n"
	pairEnd   = "<!-- " + pairMarker + ":end -->\n"
	toolBegin = "<!-- " + toolMarker + ":begin -->\n"
	toolEnd   = "<!-- " + toolMarker + ":end -->\n"
)

func Test_operation_paths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消すパス、書くパスの順に、在るものだけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a.ja.md", "a.md"}, operation{remove: "a.ja.md", write: "a.md"}.paths())
			assert.Equal(t, []string{"a.md"}, operation{write: "a.md"}.paths())
			assert.Equal(t, []string{"a.ja.md"}, operation{remove: "a.ja.md"}.paths())
		})
	})
}

func Test_contents_resolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印を中身ごと落とし、元の本文は変えない", func(t *testing.T) {
			t.Parallel()

			source := contents{"a.md": "残る\n" + toolBegin + "消える\n" + toolEnd, "b.md": pairBegin + "残る\n" + pairEnd}

			resolved, err := source.resolve(nil, toolMarker)

			require.NoError(t, err)
			assert.Equal(t, contents{"a.md": "残る\n", "b.md": source["b.md"]}, resolved)
			assert.Contains(t, source["a.md"], "消える")
		})

		t.Run("差し替えは、宣言したファイルの全部の箇所に、印より先に当てる", func(t *testing.T) {
			t.Parallel()

			source := contents{"a.md": "x-x " + pairBegin + "x\n" + pairEnd, "b.md": "x"}

			resolved, err := source.resolve([]replacement{
				{file: "a.md", from: "x-x " + pairBegin, to: pairBegin},
				{file: "b.md", from: "x", to: "yy"},
			}, pairMarker)

			require.NoError(t, err)
			assert.Equal(t, contents{"a.md": "", "b.md": "yy"}, resolved)

			resolved, err = contents{"a.md": "x x"}.resolve([]replacement{{file: "a.md", from: "x", to: "y"}}, pairMarker)

			require.NoError(t, err)
			assert.Equal(t, "y y", resolved["a.md"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない印が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := contents{"a.md": toolBegin}.resolve(nil, toolMarker)

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
		})
	})
}

func Test_contents_stale(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文に無い宣言と、ファイルの無い宣言を返す", func(t *testing.T) {
			t.Parallel()

			moved := replacement{file: "a.md", from: "動いた文"}
			gone := replacement{file: "gone.md", from: "文"}

			assert.Equal(t, []replacement{moved, gone},
				contents{"a.md": "本文"}.stale([]replacement{{file: "a.md", from: "本文"}, moved, gone}))
		})
	})
}

func Test_contents_changedFrom(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わったファイルだけを、パスの順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]operation{{write: "a.md", content: "A"}, {write: "z.md", content: "Z"}},
				contents{"z.md": "Z", "m.md": "m", "a.md": "A"}.changedFrom(contents{"z.md": "z", "m.md": "m", "a.md": "a"}))
		})
	})
}

func Test_contents_files(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスの順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a.md", "b/a.md", "z.md"}, contents{"z.md": "", "a.md": "", "b/a.md": ""}.files())
		})
	})
}

func Test_contents_without(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダの中を除き、元の本文は変えない", func(t *testing.T) {
			t.Parallel()

			source := contents{"gone/a.md": "", "gone.md": "", "a.md": ""}

			assert.Equal(t, contents{"gone.md": "", "a.md": ""}, source.without([]string{"gone"}))
			assert.Len(t, source, 3)
		})
	})
}

func Test_planFold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消えるフォルダの中は、変えず、報告もしない", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(english, contents{
				"gone/a.md":    "See [x](a.ja.md) always.\n",
				"gone/a.ja.md": "訳\n",
				"gone/a.go":    `const p = "x.ja.md"`,
			}, foldRules{removed: []string{"gone"}})

			require.NoError(t, err)
			assert.Equal(t, foldPlan{}, planned)
		})

		t.Run("英語を選ぶと、消す対訳の閉じていない印では止まらない", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(english, contents{"a.md": "# A\n", "a.ja.md": pairBegin}, foldRules{})

			require.NoError(t, err)
			assert.Equal(t, []operation{{remove: "a.ja.md"}}, planned.operations)
		})

		t.Run("選んだ言語と、言語を問わない宣言だけを当てる", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(english, contents{"t.md": "英 日 両\n"}, foldRules{replacements: []replacement{
				{file: "t.md", mode: english, from: "英", to: "1"},
				{file: "t.md", mode: japanese, from: "日", to: "2"},
				{file: "t.md", from: "両", to: "3"},
			}})

			require.NoError(t, err)
			assert.Equal(t, []operation{{write: "t.md", content: "1 日 3\n"}}, planned.operations)
			assert.Empty(t, planned.stale)
		})

		t.Run("日本語を選ぶと、日本語と、言語を問わない宣言だけを当てる", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(japanese, contents{"t.md": "英 日 両\n"}, foldRules{replacements: []replacement{
				{file: "t.md", mode: english, from: "英", to: "1"},
				{file: "t.md", mode: japanese, from: "日", to: "2"},
				{file: "t.md", from: "両", to: "3"},
			}})

			require.NoError(t, err)
			assert.Equal(t, []operation{{write: "t.md", content: "英 2 3\n"}}, planned.operations)
		})

		t.Run("日本語を選ぶと、対訳を正本の名前に変える", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(japanese, contents{"a.md": "# A\n", "a.ja.md": "# あ\n"}, foldRules{})

			require.NoError(t, err)
			assert.Equal(t, []operation{{remove: "a.ja.md", write: "a.md", content: "# あ\n"}}, planned.operations)
		})

		t.Run("Markdown でないファイルも、印を落とし、残った言及を報告する", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(english, contents{
				".graphifyignore": "keep\n",
				"z/b.go":          "const a = 1\n// " + pairMarker + ":begin\nconst b = 2\n// " + pairMarker + ":end\n",
				"a/b.go":          "\nconst p = \"a.ja.md\"\n",
			}, foldRules{})

			require.NoError(t, err)
			assert.Equal(t, []operation{{write: "z/b.go", content: "const a = 1\n"}}, planned.operations)
			assert.Equal(t, []prose{{file: "a/b.go", line: 2, text: `const p = "a.ja.md"`}}, planned.unresolved)
		})

		t.Run("残してよいと宣言した行は、前後の空白が違っても報告しない", func(t *testing.T) {
			t.Parallel()

			planned, err := planFold(english, contents{"a.go": "\tx := \"a.ja.md\"\n\ty := \"a.ja.md\"\n"},
				foldRules{allowed: []string{`x := "a.ja.md"`}})

			require.NoError(t, err)
			assert.Equal(t, []prose{{file: "a.go", line: 2, text: "\ty := \"a.ja.md\""}}, planned.unresolved)
		})

		t.Run("本文に当たらない宣言は、別の言語だけのものも、消えるフォルダのものも報告する", func(t *testing.T) {
			t.Parallel()

			other := replacement{file: "t.md", mode: japanese, from: "無い文"}
			inside := replacement{file: "gone/a.md", from: "無い文"}

			planned, err := planFold(english, contents{"t.md": "本文\n", "gone/a.md": "在る文\n"}, foldRules{
				removed:      []string{"gone"},
				replacements: []replacement{other, inside, {file: "gone/a.md", from: "在る文"}},
			})

			require.NoError(t, err)
			assert.Equal(t, []replacement{other, inside}, planned.stale)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない印が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planFold(english, contents{"a.md": pairBegin}, foldRules{})

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
		})
	})
}

func Test_planKeepBoth(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を残して印だけを落とし、パスの順に返す", func(t *testing.T) {
			t.Parallel()

			operations, err := planKeepBoth(contents{
				"z.go":  "const b = 2 // " + pairMarker + ":line\n",
				"a.md":  "# T\n\n" + pairBegin + "対訳の話\n" + pairEnd,
				"m.md":  "# 印なし\n",
				"b.mk":  "# " + toolMarker + ":begin\n",
				"id.md": "この撤去は `" + pairMarker + ":begin` で囲む。\n",
			})

			require.NoError(t, err)
			assert.Equal(t, []operation{
				{write: "a.md", content: "# T\n\n対訳の話\n"},
				{write: "z.go", content: "const b = 2\n"},
			}, operations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない印が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planKeepBoth(contents{"a.md": pairBegin})

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
		})
	})
}

func Test_foldToEnglish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳を消してから、正本の参照を落とす", func(t *testing.T) {
			t.Parallel()

			source := contents{
				"a/README.md":    "# Title\n\nEnglish | [日本語](README.ja.md)\n\nBody.\n",
				"a/README.ja.md": "# 見出し\n",
				"b.md":           "# B\n",
			}

			operations, unresolved := foldToEnglish(source, source, nil)

			assert.Equal(t, []operation{
				{remove: "a/README.ja.md"},
				{write: "a/README.md", content: "# Title\n\nBody.\n"},
			}, operations)
			assert.Empty(t, unresolved)
		})

		t.Run("印を落としただけのファイルも、元の本文と比べて挙げる", func(t *testing.T) {
			t.Parallel()

			operations, _ := foldToEnglish(contents{"a.md": pairBegin + pairEnd + "a\n"}, contents{"a.md": "a\n"}, nil)

			assert.Equal(t, []operation{{write: "a.md", content: "a\n"}}, operations)
		})

		t.Run("宣言した行を落とし、対訳に触れた文を報告する", func(t *testing.T) {
			t.Parallel()

			source := contents{"a.md": "drop\nSee [it](a.ja.md) before editing.\n", "a.ja.md": "訳\n"}

			operations, unresolved := foldToEnglish(source, source, []string{"drop"})

			assert.Equal(t, operation{write: "a.md", content: "See [it](a.ja.md) before editing.\n"}, operations[1])
			assert.Equal(t, []prose{{file: "a.md", line: 2, text: "See [it](a.ja.md) before editing."}}, unresolved)
		})

		t.Run("同じ名前でも、別のフォルダの対訳が残らない参照だけを落とす", func(t *testing.T) {
			t.Parallel()

			source := contents{"a/README.ja.md": "", "b/x.md": "[日本語](../a/README.ja.md)\n[日本語](README.ja.md)\n"}

			operations, _ := foldToEnglish(source, source, nil)

			assert.Equal(t, "[日本語](README.ja.md)\n", operations[1].content)
		})
	})
}

func Test_foldToJapanese(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本のフロントマターを移し、注記と自分への参照を落とし、ほかの対訳への参照を直す", func(t *testing.T) {
			t.Parallel()

			source := contents{
				"a/SKILL.md":    "---\nname: a\n---\n\n# A\n",
				"a/SKILL.ja.md": "> `SKILL.md` の訳です。\n\n# あ\n\n[English](SKILL.md) | 日本語\n\n[b](../b/README.ja.md) を読む。\n",
			}

			operations, unresolved := foldToJapanese(source, source, nil)

			assert.Equal(t, []operation{{
				remove:  "a/SKILL.ja.md",
				write:   "a/SKILL.md",
				content: "---\nname: a\n---\n\n# あ\n\n[b](../b/README.md) を読む。\n",
			}}, operations)
			assert.Empty(t, unresolved)
		})

		t.Run("正本の無い対訳も、正本の名前に変える", func(t *testing.T) {
			t.Parallel()

			source := contents{"orphan.ja.md": "# 訳\n"}

			operations, _ := foldToJapanese(source, source, nil)

			assert.Equal(t, []operation{{remove: "orphan.ja.md", write: "orphan.md", content: "# 訳\n"}}, operations)
		})

		t.Run("対訳の無い文書は、参照が変わるものだけを挙げる", func(t *testing.T) {
			t.Parallel()

			source := contents{"agent.md": "[b](b/README.ja.md)\n", "plain.md": "# 平文\n"}

			operations, _ := foldToJapanese(source, source, nil)

			assert.Equal(t, []operation{{write: "agent.md", content: "[b](b/README.md)\n"}}, operations)
		})

		t.Run("対訳と、対訳の無い文書の、どちらの直せない行も、撤去した後の名前で報告する", func(t *testing.T) {
			t.Parallel()

			source := contents{"a.ja.md": "`*.ja.md` を除く。\n", "agent.md": "skip `*.ja.md` files\n"}

			_, unresolved := foldToJapanese(source, source, nil)

			assert.Equal(t, []prose{
				{file: "a.md", line: 1, text: "`*.ja.md` を除く。"},
				{file: "agent.md", line: 1, text: "skip `*.ja.md` files"},
			}, unresolved)
		})

		t.Run("宣言した行を、対訳からも、対訳の無い文書からも落とす", func(t *testing.T) {
			t.Parallel()

			source := contents{"a.ja.md": "drop\nあ\n", "b.md": "drop\nb\n"}

			operations, _ := foldToJapanese(source, source, []string{"drop"})

			assert.Equal(t, []operation{
				{remove: "a.ja.md", write: "a.md", content: "あ\n"},
				{write: "b.md", content: "b\n"},
			}, operations)
		})
	})
}

func Test_translationMentions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳の名前が在る行を、行番号を付けて返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []prose{{file: "a.go", line: 2, text: "b.ja.md"}}, translationMentions("a.go", "a.md\nb.ja.md\n"))
		})
	})
}

func Test_isTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Markdown と、印を持ち得るファイルに当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isTarget("a.md"))
			assert.True(t, isTarget("a.go"))
			assert.False(t, isTarget("a.png"))
			assert.False(t, isTarget("vendor/a.md"))
		})
	})
}

func Test_isMarkedNonMarkdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた拡張子と、名前を挙げたファイルに当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isMarkedNonMarkdown("a/b.mk"))
			assert.True(t, isMarkedNonMarkdown(".graphifyignore"))
			assert.False(t, isMarkedNonMarkdown("a/.graphifyignore"))
			assert.False(t, isMarkedNonMarkdown("a.md"))
			assert.False(t, isMarkedNonMarkdown("a.json"))
			assert.False(t, isMarkedNonMarkdown("node_modules/a.ts"))
		})
	})
}

func Test_isUnder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じパスと、その中に当たり、名前の始まりが同じだけのものには当たらない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isUnder("a/b", []string{"x", "a/b"}))
			assert.True(t, isUnder("a/b/c.md", []string{"a/b"}))
			assert.False(t, isUnder("a/bc.md", []string{"a/b"}))
			assert.False(t, isUnder("a/b", nil))
		})
	})
}

func Test_pointsInto(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いてあるファイルの場所から解決して比べる", func(t *testing.T) {
			t.Parallel()

			points := pointsInto("a/b.md", []string{"a/x.md"})

			assert.True(t, points("x.md#節"))
			assert.True(t, points("../a/x.md"))
			assert.False(t, points("../x.md"))
			assert.False(t, points("https://example.com/a/x.md"))
		})
	})
}
