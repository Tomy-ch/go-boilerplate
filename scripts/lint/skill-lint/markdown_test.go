package main

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func texts(lines []sourceLine) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, line.text)
	}

	return out
}

func Test_isSpace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("垂直タブ、NBSP、全角の空白、U+FEFF を空白とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isSpace('\v'))
			assert.True(t, isSpace('\u00A0'))
			assert.True(t, isSpace('\u3000'))
			assert.True(t, isSpace('\uFEFF'))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("U+0085 と、ふつうの文字を空白とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isSpace('\u0085'))
			assert.False(t, isSpace('a'))
		})
	})
}

func Test_trimSpace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両端の空白を除き、間の空白と U+0085 を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\u0085a b", trimSpace("\uFEFF\u3000\u0085a b\v\r"))
		})
	})
}

func Test_linesOutsideFence(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フェンスの外の行を、行番号を添えて返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []sourceLine{{"外", 1}, {"外2", 5}}, linesOutsideFence("外\n```sh\n中\n```\n外2"))
		})

		t.Run("字下げしたフェンスと、全角の空白で字下げしたフェンスも外す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"- a", "外"}, texts(linesOutsideFence("- a\n  ```\n中\n  ```\n外")))
			assert.Equal(t, []string{"外"}, texts(linesOutsideFence("\u3000```\n中\n\u00A0```\n外")))
		})

		t.Run("内側の短いフェンスで閉じない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"外"}, texts(linesOutsideFence("````markdown\n```json\n{}\n```\n````\n外")))
		})

		t.Run("チルダのフェンスは、同じ記号でだけ閉じる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"外"}, texts(linesOutsideFence("~~~\n```\n~~~~\n外")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("情報の文字列を持つ行では閉じない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"外"}, texts(linesOutsideFence("```\n``` sh\n中\n```\n外")))
		})

		t.Run("復帰文字で終わる行を、フェンスの始まりとみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"```\r", "中\r"}, texts(linesOutsideFence("```\r\n中\r")))
		})

		t.Run("閉じないフェンスより後を返さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"外"}, texts(linesOutsideFence("外\n```\n中")))
		})
	})
}

func Test_inlineCode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を、前後の空白を落として順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"make go-lint", "b"}, inlineCode("実行は ` make go-lint ` と `b`"))
		})

		t.Run("重ねた記号の中身も返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, inlineCode("``a`` `b`"))
		})

		t.Run("開きと閉じの長さが違えば、短い側で組にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "x"}, inlineCode("```a`` ``x`"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じない記号と、記号の無い行からは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, inlineCode("ただの散文"))
			assert.Empty(t, inlineCode("閉じない `a"))
		})
	})
}

func Test_splitFrontmatter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲まれた行を返す", func(t *testing.T) {
			t.Parallel()

			lines, ok := splitFrontmatter("---\nname: x\n---\n本文\n---")
			assert.True(t, ok)
			assert.Equal(t, []string{"name: x"}, lines)
		})

		t.Run("空の囲いも、囲いとして扱う", func(t *testing.T) {
			t.Parallel()

			lines, ok := splitFrontmatter("---\n---\n")
			assert.True(t, ok)
			assert.Empty(t, lines)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭が囲いでないものと、閉じないものを、無いと返す", func(t *testing.T) {
			t.Parallel()

			_, heading := splitFrontmatter("# 見出し\n---\n---\n")
			_, open := splitFrontmatter("---\nname: x\n")
			assert.False(t, heading)
			assert.False(t, open)
		})
	})
}

func Test_parseFrontmatterKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーと値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{"name": "commit", "model": "sonnet"},
				parseFrontmatterKeys([]string{"name: commit", "model:   sonnet "}))
		})

		t.Run("折り畳んだ値を、次のキーの手前まで連結する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{"description": "1 行目 2 行目", "name": "x"},
				parseFrontmatterKeys([]string{"description: >-", "  1 行目", "  2 行目", "name: x"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの折り畳みの印でも、続きが無ければ空にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{"description": "", "name": "x"}, parseFrontmatterKeys([]string{"description: >-", "name: x"}))
			assert.Equal(t, map[string]string{"description": "", "name": "x"}, parseFrontmatterKeys([]string{"description: >", "name: x"}))
			assert.Equal(t, map[string]string{"description": "", "name": "x"}, parseFrontmatterKeys([]string{"description: |", "name: x"}))
			assert.Equal(t, map[string]string{"description": "", "name": "x"}, parseFrontmatterKeys([]string{"description: |-", "name: x"}))
		})

		t.Run("復帰文字で終わる行を、キーとみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, parseFrontmatterKeys([]string{"name: x\r"}))
		})

		t.Run("キーの形をしない行を無視する", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, parseFrontmatterKeys([]string{"  - list item", "# a: b"}))
		})
	})
}

func Test_foldScalar(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行を挟んでも、字下げの続く間は連結する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a  b", foldScalar([]string{"  a", "", "\tb", "c: d", "  e"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続きが無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, foldScalar([]string{"name: x"}))
		})
	})
}

func Test_numberedSections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全角の空白と、いちばん深い見出しを受け取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[float64]bool{3: true}, numberedSections("##\u30003.\u3000題"))
			assert.Equal(t, map[float64]bool{4: true}, numberedSections("###### 4. 題"))
			assert.Equal(t, map[float64]bool{5: true}, numberedSections("## 5."))
		})

		t.Run("番号の付いた 2 段目以下の見出しから、番号を集める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[float64]bool{0: true, 3: true, 99: true}, numberedSections("# 題\n## 0. 序\n### 3. 小節\n## 99."))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小数の付いた見出しを節とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, numberedSections("### 1.2 題"))
		})

		t.Run("1 段目・番号の無い見出し・フェンスの中を数えない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, numberedSections("# 1. 題\n## Contract\n## 7章\n```md\n## 7. 出力例\n```"))
		})
	})
}

func Test_sectionRefs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("大文字の Section・数字を含む名前・全角の空白を受け取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []sectionRef{{"a2", 3}}, sectionRefs("`a2` Section 3"))
			assert.Equal(t, []sectionRef{{"a", 3}}, sectionRefs("`a`\u3000の\u00A0section\u30003"))
			assert.Equal(t, []sectionRef{{"a", 77}}, sectionRefs("`a`\uFEFF§77"))
		})

		t.Run("3 つの書き方を拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []sectionRef{{"repo-ops", 19}}, sectionRefs("`repo-ops` §19 を見よ"))
			assert.Equal(t, []sectionRef{{"repo-ops", 0}}, sectionRefs("see `repo-ops` section 0"))
			assert.Equal(t, []sectionRef{{"repo-ops", 21}}, sectionRefs("`repo-ops` の §21"))
		})

		t.Run("1 行の複数の参照をすべて拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []sectionRef{{"a", 1}, {"b", 2}}, sectionRefs("`a` §1 と `b` §2"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記号で囲んでいない名前と、番号の無い名前を拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, sectionRefs("RFC 7235 section 3"))
			assert.Empty(t, sectionRefs("`repo-ops` を読む"))
		})
	})
}

func Test_sectionNumber(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の 0 を無視して数にする", func(t *testing.T) {
			t.Parallel()

			assert.InDelta(t, 7, sectionNumber("007"), 0)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表せない桁の番号を、無限大として残す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, math.IsInf(sectionNumber(strings.Repeat("9", 400)), 1))
			assert.NotEqual(t, sectionNumber("10000000000000000000"), sectionNumber("20000000000000000000"))
		})
	})
}
