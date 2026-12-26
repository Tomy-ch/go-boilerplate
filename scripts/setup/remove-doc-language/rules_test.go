package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func removes(targets ...string) func(string) bool {
	return func(target string) bool { return slices.Contains(targets, target) }
}

func Test_redactor_redact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクと区切りだけになる行を落とし、空行を重ねない", func(t *testing.T) {
			t.Parallel()

			content, unresolved := redactor{
				file:     "README.md",
				removed:  removes("README.ja.md"),
				vanished: namesAnyTranslation,
			}.redact(
				"a\n\nEnglish | [日本語](README.ja.md)\n\nb\n",
			)

			assert.Equal(t, "a\n\nb\n", content)
			assert.Empty(t, unresolved)
		})

		t.Run("先頭の行を落としたら、続く空行も落とす", func(t *testing.T) {
			t.Parallel()

			content, _ := redactor{
				file:     "README.md",
				removed:  removes("README.ja.md"),
				vanished: namesAnyTranslation,
			}.redact(
				"> `README.ja.md` は日本語訳です。\n\n# 見出し\n",
			)

			assert.Equal(t, "# 見出し\n", content)
		})

		t.Run("落とした行の前が文なら、後の空行を残す", func(t *testing.T) {
			t.Parallel()

			content, _ := redactor{
				file:     "README.md",
				removed:  removes("README.ja.md"),
				vanished: namesAnyTranslation,
			}.redact(
				"a\n[日本語](README.ja.md)\n\nb\n",
			)

			assert.Equal(t, "a\n\nb\n", content)
		})

		t.Run("元から続いている空行には触れない", func(t *testing.T) {
			t.Parallel()

			content, _ := redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.redact("a\n\n\nb\n")

			assert.Equal(t, "a\n\n\nb\n", content)
		})

		t.Run("機械で直せない行は、変えずに、ファイルと行番号を付けて返す", func(t *testing.T) {
			t.Parallel()

			content, unresolved := redactor{
				file:     "README.md",
				removed:  removes("README.ja.md"),
				vanished: namesAnyTranslation,
			}.redact(
				"a\nSee [it](README.ja.md) before editing.\n",
			)

			assert.Equal(t, "a\nSee [it](README.ja.md) before editing.\n", content)
			assert.Equal(t, []prose{{file: "README.md", line: 2, text: "See [it](README.ja.md) before editing."}}, unresolved)
		})
	})
}

func Test_redactor_judge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言した行は、前後の空白が違っても落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, cut, redactor{removed: noTarget, vanished: noTarget, declared: []string{"drop me"}}.judge("  drop me "))
		})

		t.Run("消えた側を指す参照の定義は落とし、残る側を指すものは残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				cut,
				redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.judge("[ADR-0035]: README.ja.md"),
			)
			assert.Equal(
				t,
				keep,
				redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.judge("[ADR-0035]: other.ja.md"),
			)
		})

		t.Run("消えた側を指さないリンクは残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				keep,
				redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.judge("[other](../other/README.md)"),
			)
		})

		t.Run("対訳が在ると述べる注記は落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				cut,
				redactor{
					file:     "README.md",
					removed:  removes("README.ja.md"),
					vanished: namesAnyTranslation,
				}.judge(
					"See [it](README.ja.md) for the Japanese version.",
				),
			)
		})

		t.Run("リンクでない言及は、vanished が当たれば報告する", func(t *testing.T) {
			t.Parallel()

			line := "Update `README.ja.md` whenever the table changes."

			assert.Equal(t, report, redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.judge(line))
			assert.Equal(t, keep, redactor{removed: noTarget, vanished: noTarget}.judge(line))
		})

		t.Run("残るリンクの行き先に在る名前は、言及に数えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				keep,
				redactor{file: "README.md", removed: removes("README.ja.md"), vanished: namesAnyTranslation}.judge("See [b](b/README.ja.md)."),
			)
		})
	})
}

func Test_isScanTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物と依存物を除いた Markdown に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isScanTarget("internal/domain/README.ja.md"))
			assert.False(t, isScanTarget("internal/domain/user.go"))
			assert.False(t, isScanTarget("docs/portal/guides/ja/overview.ja.md"))
		})
	})
}

func Test_isExcluded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めたフォルダの下に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isExcluded("vendor/example/README.md"))
			assert.True(t, isExcluded("docs/godoc/a.md"))
			assert.False(t, isExcluded("docs/rules.md"))
			assert.False(t, isExcluded("a/vendor/README.md"))
		})
	})
}

func Test_canonicalOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳なら、隣の正本を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs/rules.md", canonicalOf("docs/rules.ja.md"))
		})

		t.Run("対訳でなければ、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs/rules.md", canonicalOf("docs/rules.md"))
		})
	})
}

func Test_translationsIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本の無い対訳も含め、走査の対象でないものを除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]string{"a/README.ja.md", "orphan.ja.md"},
				translationsIn([]string{"a/README.ja.md", "a/README.md", "a/main.go", "docs/godoc/x.ja.md", "orphan.ja.md"}))
		})
	})
}

func Test_stripLinks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行き先が当たるリンクだけを、文字ごと取り除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a  [c](c.md)", stripLinks("a [b](b.md) [c](c.md)", removes("b.md")))
		})

		t.Run("題の付いたリンクも、行き先で見分ける", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, stripLinks(`[b](b.md "題")`, removes("b.md")))
		})

		t.Run("括弧の中が 1,024 文字までのリンクに当たる", func(t *testing.T) {
			t.Parallel()

			longest := strings.Repeat("a", 1024)

			assert.Empty(t, stripLinks("[b]("+longest+")", anyTarget))
			assert.Equal(t, "[b]("+longest+"a)", stripLinks("[b]("+longest+"a)", anyTarget))
		})
	})
}

func Test_anyTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの行き先にも当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, anyTarget(""))
		})
	})
}

func Test_noTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの行き先にも当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, noTarget("a.md"))
		})
	})
}

func Test_hrefOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後の空白と、行き先の後の題を除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a.md", hrefOf(` a.md "題"`))
			assert.Equal(t, "a.md", hrefOf("a.md"))
			assert.Empty(t, hrefOf(" "))
		})
	})
}

func Test_namesAnyTranslation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳の名前か、対訳に当たる形が在れば当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, namesAnyTranslation("Update `README.ja.md` too."))
			assert.True(t, namesAnyTranslation("skip `*.ja.md` files"))
			assert.True(t, namesAnyTranslation("`README.md` と `a.ja.md`"))
			assert.False(t, namesAnyTranslation("Update `README.md` too."))
			assert.True(t, namesAnyTranslation("`.ja.md` を除く"))
		})
	})
}

func Test_describesAPair(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本と対訳を並べた行に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, describesAPair("- `env/README.md`, `env/README.ja.md` — 表の形式"))
			assert.False(t, describesAPair("`a/README.md` と `b/README.ja.md`"))
		})

		t.Run("対訳に当たる形に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, describesAPair("skip `*.ja.md` files"))
			assert.True(t, describesAPair("skip `?.ja.md` files"))
		})

		t.Run("名前の無い接尾辞に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, describesAPair("- 書き込み: `docs/design/context-map.md` と隣の `.ja.md` のみ"))
		})

		t.Run("ほかの文書の対訳だけを名指す行には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, describesAPair("- `architecture.ja.md`"))
			assert.False(t, describesAPair("- `architecture.md`"))
		})
	})
}

func Test_isTranslationNotice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英語か日本語の、対訳の注記に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isTranslationNotice("> このファイルは `SKILL.md` の日本語参考訳です。"))
			assert.True(t, isTranslationNotice("A Japanese reference translation is available at `SKILL.ja.md`."))
			assert.False(t, isTranslationNotice("This document defines the architecture rules."))
		})
	})
}

func Test_isNavigationOnly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクと言語の名前だけの行に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isNavigationOnly("[Controller README](../README.md) | 日本語: "))
			assert.False(t, isNavigationOnly("See [the guide](../README.md) before editing."))
		})
	})
}

func Test_isDecorationOnly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語の名前と区切りの記号だけの行に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isDecorationOnly(" English | "))
			assert.True(t, isDecorationOnly("> - 日本語版：、。*"))
			assert.True(t, isDecorationOnly(""))
			assert.False(t, isDecorationOnly("See  for the version."))
		})

		t.Run("長い名前から先に外し、一部だけを残さない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isDecorationOnly("English canonical: "))
			assert.True(t, isDecorationOnly("日本語版"))
		})
	})
}

func Test_rewriteTranslationLinks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳の名前をすべて正本の名前に変え、ほかは変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "[x](../a/README.md) b.md c.md\n", rewriteTranslationLinks("[x](../a/README.ja.md) b.ja.md c.md\n"))
		})

		t.Run("名前の無い接尾辞は変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "`.ja.md`", rewriteTranslationLinks("`.ja.md`"))
		})
	})
}

func Test_stripLeadingTranslationNote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("冒頭の、正本に触れた引用を、続く空行ごと落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "# 見出し\n", stripLeadingTranslationNote("> 1 行目 `X.md`\n> 2 行目\n\n# 見出し\n", "X.md"))
		})

		t.Run("フロントマターの後の引用も落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"---\nname: a\n---\n\n# 見出し\n",
				stripLeadingTranslationNote("---\nname: a\n---\n\n> `X.md` の訳\n\n# 見出し\n", "X.md"))
		})

		t.Run("正本に触れない引用、本文の中の引用、閉じていないフロントマターは変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "> 補足です。\n\n# 見出し\n", stripLeadingTranslationNote("> 補足です。\n\n# 見出し\n", "X.md"))
			assert.Equal(t, "# 見出し\n\n> `X.md` を参照。\n", stripLeadingTranslationNote("# 見出し\n\n> `X.md` を参照。\n", "X.md"))
			assert.Equal(t, "---\nname: a\n\n> `X.md` の訳\n", stripLeadingTranslationNote("---\nname: a\n\n> `X.md` の訳\n", "X.md"))
		})

		t.Run("引用だけの文書は、空にする", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, stripLeadingTranslationNote("> `X.md` の訳", "X.md"))
		})
	})
}

func Test_skipLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たる行を飛ばした位置を返し、終わりを越えない", func(t *testing.T) {
			t.Parallel()

			lines := []string{"", "", "a"}

			assert.Equal(t, 2, skipLines(lines, 0, isBlank))
			assert.Equal(t, 2, skipLines(lines, 2, isBlank))
			assert.Equal(t, 2, skipLines(lines[:2], 0, isBlank))
		})
	})
}

func Test_isBlank(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白だけの行に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isBlank(" \t\r"))
			assert.True(t, isBlank(""))
			assert.False(t, isBlank("a"))
		})
	})
}

func Test_isQuote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("字下げした引用にも当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isQuote("  > a"))
			assert.True(t, isQuote(">"))
			assert.False(t, isQuote("a > b"))
		})
	})
}

func Test_transplantFrontmatter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳に無いフロントマターを、正本から移す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"---\nname: commit\n---\n\n# コミット\n",
				transplantFrontmatter("---\nname: commit\n---\n\n# Commit\n", "\n\n# コミット\n"))
		})

		t.Run("対訳に在れば、対訳のものを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "---\nname: ja\n---\n\n# 見出し\n",
				transplantFrontmatter("---\nname: en\n---\n\n# Heading\n", "---\nname: ja\n---\n\n# 見出し\n"))
		})

		t.Run("正本に無ければ、何も移さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\n# 見出し\n", transplantFrontmatter("# Heading\n", "\n# 見出し\n"))
		})
	})
}

func Test_frontmatterOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りの行ごと返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "---\na: 1\n---\n", frontmatterOf("---\na: 1\n---\n\n本文\n---\n"))
		})

		t.Run("先頭に無いか、閉じていなければ、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, frontmatterOf("\n---\na: 1\n---\n"))
			assert.Empty(t, frontmatterOf("---\na: 1\n"))
		})
	})
}

func Test_resolveTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照元のフォルダから解決する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "internal/domain/README.ja.md", resolveTarget("README.ja.md", "internal/domain"))
			assert.Equal(t, "internal/README.md", resolveTarget("../README.md", "internal/domain"))
			assert.Equal(t, "README.md", resolveTarget("./README.md", "."))
		})

		t.Run("節と問い合わせの部分を落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs/rules.md", resolveTarget("rules.md#layer", "docs"))
			assert.Equal(t, "docs/rules.md", resolveTarget("rules.md?plain=1#layer", "docs"))
		})

		t.Run("フォルダを指す参照は、末尾の / を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs/adr/", resolveTarget("adr/", "docs"))
		})

		t.Run("外部の URL と、同じ文書の中を指す参照は、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, resolveTarget("https://example.com/README.md", "docs"))
			assert.Empty(t, resolveTarget("MAILTO:a@example.com", "docs"))
			assert.Empty(t, resolveTarget("#anchor", "docs"))
		})
	})
}
