package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func html(marker string) string { return "<!-- " + marker + " -->" }

func lines(text ...string) string { return strings.Join(text, "\n") }

func Test_markerPattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのコメント記号に続く印にも当たる", func(t *testing.T) {
			t.Parallel()

			pattern := markerPattern("begin")
			assert.True(t, pattern.MatchString("// "+"sample-api:begin"))
			assert.True(t, pattern.MatchString("#"+"boilerplate-only:begin"))
			assert.True(t, pattern.MatchString("%% "+"sample-api:begin"))
			assert.True(t, pattern.MatchString(html("boilerplate-only:begin")))
		})

		t.Run("撤去する道具と同じ空白を、記号の後に許す", func(t *testing.T) {
			t.Parallel()

			pattern := markerPattern("end")
			assert.True(t, pattern.MatchString("<!--\v"+"boilerplate-only:end -->"))
			assert.True(t, pattern.MatchString("<!--\uFEFF"+"boilerplate-only:end -->"))
			assert.False(t, pattern.MatchString("<!--\u0085"+"boilerplate-only:end -->"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記号の無い語と、別の印に当たらない", func(t *testing.T) {
			t.Parallel()

			pattern := markerPattern("begin")
			assert.False(t, pattern.MatchString("boilerplate-only:begin"))
			assert.False(t, pattern.MatchString(html("setup-localize:begin")))
			assert.False(t, pattern.MatchString(html("boilerplate-only:beginning")))
		})
	})
}

func Test_survivingText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲った領域を印ごと落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "keep\nkeep2", survivingText(lines(
				"keep", html("boilerplate-only:begin"), "drop", html("boilerplate-only:end"), "keep2",
			)))
			assert.Equal(t, "keep", survivingText(lines("keep", "// "+"sample-api:begin", "drop", "// "+"sample-api:end")))
		})

		t.Run("行の印の付いた行だけを落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "keep\nkeep2", survivingText(lines("keep", "drop "+html("boilerplate-only:line"), "keep2")))
		})

		t.Run("入れ子を深さで数える", func(t *testing.T) {
			t.Parallel()

			begin, end := "# "+"sample-api:begin", "# "+"sample-api:end"
			assert.Equal(t, "keep\nkeep2", survivingText(lines("keep", begin, begin, "drop", end, "drop2", end, "keep2")))
		})

		t.Run("差し替えの上流側を落とし、退避した側をコメントから戻す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "general form\ntail", survivingText(lines(
				html("boilerplate-only:replace-begin"), "upstream only",
				html("boilerplate-only:replace-with"), html("= general form"),
				html("boilerplate-only:replace-end"), "tail",
			)))
		})

		t.Run("印が無ければそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a\nb\n", survivingText("a\nb\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応の無い終わりの印が、以降の本文を落とさない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "keep", survivingText(lines(html("boilerplate-only:end"), "keep")))
		})

		t.Run("印の書き方を述べた散文と、別の名前の印を境目にしない", func(t *testing.T) {
			t.Parallel()

			prose := lines(`rg "boilerplate-only:begin" docs/`, "keep", html("setup-localize:begin"), "keep2")
			assert.Equal(t, prose, survivingText(prose))
		})
	})
}

func Test_markerStripper_keep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲いの外の行を残す", func(t *testing.T) {
			t.Parallel()

			var stripper markerStripper
			text, ok := stripper.keep("body")
			assert.True(t, ok)
			assert.Equal(t, "body", text)
		})

		t.Run("退避した側の行を、コメントから戻して残す", func(t *testing.T) {
			t.Parallel()

			stripper := markerStripper{side: sideEscrow}
			text, ok := stripper.keep("# = body")
			assert.True(t, ok)
			assert.Equal(t, "body", text)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲いの中・上流側・印の行を残さない", func(t *testing.T) {
			t.Parallel()

			_, inBlock := (&markerStripper{depth: 1}).keep("body")
			_, upstream := (&markerStripper{side: sideUpstream}).keep("body")
			_, marker := (&markerStripper{}).keep(html("sample-api:replace-end"))
			_, marked := (&markerStripper{}).keep("body " + html("sample-api:line"))
			assert.False(t, inBlock)
			assert.False(t, upstream)
			assert.False(t, marker)
			assert.False(t, marked)
		})
	})
}

func Test_markerStripper_enterReplaceSide(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("差し替えの印ごとに側を切り替える", func(t *testing.T) {
			t.Parallel()

			var stripper markerStripper
			assert.True(t, stripper.enterReplaceSide(html("sample-api:replace-begin")))
			assert.Equal(t, sideUpstream, stripper.side)
			assert.True(t, stripper.enterReplaceSide(html("sample-api:replace-with")))
			assert.Equal(t, sideEscrow, stripper.side)
			assert.True(t, stripper.enterReplaceSide(html("sample-api:replace-end")))
			assert.Equal(t, sideNone, stripper.side)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの行では側を変えない", func(t *testing.T) {
			t.Parallel()

			stripper := markerStripper{side: sideEscrow}
			assert.False(t, stripper.enterReplaceSide(html("sample-api:begin")))
			assert.Equal(t, sideEscrow, stripper.side)
		})
	})
}

func Test_uncommentEscrow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行のコメントを、字下げごと戻す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "substitute()", uncommentEscrow("  // = substitute()"))
			assert.Equal(t, "  indented", uncommentEscrow("# =   indented"))
		})

		t.Run("HTML のコメントを、閉じの手前の空白を除いて戻す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "general form", uncommentEscrow("<!-- = general form  -->"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退避の形でない行を落とさず、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "raw line", uncommentEscrow("raw line"))
		})
	})
}
