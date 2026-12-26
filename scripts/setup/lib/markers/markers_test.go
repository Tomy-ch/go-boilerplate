package markers

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func doc(lines ...string) string {
	return strings.Join(lines, "\n")
}

func Test_SyntaxError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み立てた文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "message", (&SyntaxError{reason: ErrNestedReplace, message: "message"}).Error())
		})
	})
}

func Test_SyntaxError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("原因を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&SyntaxError{reason: ErrNestedReplace, message: "message"}).Unwrap(), ErrNestedReplace)
		})
	})
}

func Test_Strip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間を印の行ごと取り除き、取り除いた行数を数える", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("keep", "# setup-localize:begin", "drop", "# setup-localize:end", "keep2"), "setup-localize")
			require.NoError(t, err)
			assert.Equal(t, doc("keep", "keep2"), got.Content)
			assert.Equal(t, 3, got.Removed)
		})

		t.Run("別名の印には反応しない", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("keep", "# sample:begin", "keep2", "# sample:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep", "# sample:begin", "keep2", "# sample:end"), got.Content)
			assert.Equal(t, 0, got.Removed)
		})

		t.Run("行の印はその行だけを取り除く", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("a # m:line", "b"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("b"), got.Content)
			assert.Equal(t, 1, got.Removed)
		})

		t.Run("HTML コメントの印も拾う", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("| row | <!-- m:line --> |", "keep"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep"), got.Content)
		})

		t.Run("mermaid コメントの印も拾う", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("flowchart TB", "  %% m:begin", "  Node[\"gone/\"]", "  %% m:end", "  Keep"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("flowchart TB", "  Keep"), got.Content)
		})

		t.Run("コメント記号の無い同じ文字列には反応しない", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("grep \"m:begin\"", "m:line"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("grep \"m:begin\"", "m:line"), got.Content)
			assert.Equal(t, 0, got.Removed)
		})

		t.Run("後ろに文字が続く印には反応しない", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:lines", "# m:beginning"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("# m:lines", "# m:beginning"), got.Content)
			assert.Equal(t, 0, got.Removed)
		})

		t.Run("コメント記号と印の間は、全角の空白でも空いていなくても拾う", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("#m:line", "//　m:line", "keep"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep"), got.Content)
			assert.Equal(t, 2, got.Removed)
		})

		t.Run("入れ子の区間を深さで数える", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("keep", "# m:begin", "# m:begin", "drop", "# m:end", "drop2", "# m:end", "keep2"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep", "keep2"), got.Content)
			assert.Equal(t, 6, got.Removed)
		})

		t.Run("置換は有効側を取り除き、退避側を本文に戻す", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-begin", "  active()", "# m:replace-with", "  // = substitute()", "# m:replace-end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("  substitute()"), got.Content)
			assert.Equal(t, 4, got.Removed)
		})

		t.Run("mermaid コメントの退避行を本文に戻す", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc(
				"  %% m:replace-begin",
				"  Node[\"sample/\"]",
				"  %% m:replace-with",
				"  %% = Node[\"yours/\"]",
				"  %% m:replace-end",
			), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("  Node[\"yours/\"]"), got.Content)
		})

		t.Run("HTML コメントの退避行を、空の行も含めて本文に戻す", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc(
				"<!-- m:replace-begin -->", "upstream only", "<!-- m:replace-with -->",
				"<!-- = first -->", "<!-- = -->", "<!-- = second -->", "<!-- m:replace-end -->",
			), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("first", "", "second"), got.Content)
		})

		t.Run("取り除いた跡で隣り合う空行を 1 つにする", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("keep", "", "# m:begin", "drop", "# m:end", "", "keep2"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep", "", "keep2"), got.Content)
			assert.Equal(t, 4, got.Removed)
		})

		t.Run("行の印の跡でも空行を 1 つにする", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("keep", "", "drop # m:line", "", "keep2"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep", "", "keep2"), got.Content)
			assert.Equal(t, 2, got.Removed)
		})

		t.Run("引用の間の区間を抜いたら、引用の段落区切りを置く", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("> A", "", "# m:begin", "> sample", "# m:end", "", "> B"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("> A", ">", "> B"), got.Content)
		})

		t.Run("継ぎ目の片側だけが引用なら空行のままにする", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("> A", "", "# m:begin", "sample", "# m:end", "", "text"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("> A", "", "text"), got.Content)
		})

		t.Run("末尾が引用の継ぎ目で終わっても空行を残す", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("> A", "", "# m:begin", "> sample", "# m:end", ""), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("> A", ""), got.Content)
		})

		t.Run("先頭の区間を抜いたら、残った空行も落とす", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:begin", "drop", "# m:end", "", "keep"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("keep"), got.Content)
		})

		t.Run("先頭の区間の直後が引用でも、段落区切りを差し込まない", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:begin", "drop", "# m:end", "", "> A"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("> A"), got.Content)
		})

		t.Run("取り除いていない箇所の連続する空行は残す", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("```sh", "a", "", "", "b", "```", "", "# m:begin", "drop", "# m:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("```sh", "a", "", "", "b", "```", ""), got.Content)
		})

		t.Run("CRLF の本文でも印を取り除き、残る行の CR を保つ", func(t *testing.T) {
			t.Parallel()

			got, err := Strip("a\r\n# m:begin\r\nb\r\n# m:end\r\nc # m:line\r\nd\r\n", "m")
			require.NoError(t, err)
			assert.Equal(t, "a\r\nd\r\n", got.Content)
			assert.Equal(t, 4, got.Removed)
		})

		t.Run("印の名前を正規表現として読まない", func(t *testing.T) {
			t.Parallel()

			got, err := Strip("# a.b:line", "a.b")
			require.NoError(t, err)
			assert.Equal(t, 1, got.Removed)

			got, err = Strip("# axb:line", "a.b")
			require.NoError(t, err)
			assert.Zero(t, got.Removed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない区間", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:begin", "x"), "m")
			require.ErrorIs(t, err, ErrBlockNotEnded)
			require.ErrorContains(t, err, "m:begin に対応する m:end が見つかりません")
			assert.Zero(t, got)
		})

		t.Run("始まりの無い区間の終わり", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:end"), "m")
			require.ErrorIs(t, err, ErrBlockNotBegun)
			require.ErrorContains(t, err, "m:end に対応する m:begin が見つかりません")
			assert.Zero(t, got)
		})

		t.Run("入れ子の置換", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-begin", "# m:replace-begin"), "m")
			require.ErrorIs(t, err, ErrNestedReplace)
			require.ErrorContains(t, err, "入れ子")
			assert.Zero(t, got)
		})

		t.Run("始まりの無い置換の終わり", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-end"), "m")
			require.ErrorIs(t, err, ErrReplaceNotBegun)
			require.ErrorContains(t, err, "m:replace-end に対応する m:replace-begin が見つかりません")
			assert.Zero(t, got)
		})

		t.Run("始まりの無い置換の切り替え", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-with"), "m")
			require.ErrorIs(t, err, ErrReplaceNotBegun)
			require.ErrorContains(t, err, "m:replace-with に対応する m:replace-begin が見つかりません")
			assert.Zero(t, got)
		})

		t.Run("閉じていない置換", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-begin", "x", "# m:replace-with", "# = x"), "m")
			require.ErrorIs(t, err, ErrReplaceNotEnded)
			require.ErrorContains(t, err, "m:replace-end が見つかりません")
			assert.Zero(t, got)
		})

		t.Run("退避コメントでない行", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-begin", "# m:replace-with", "  raw()", "# m:replace-end"), "m")
			require.ErrorIs(t, err, ErrNotSubstitute)
			require.ErrorContains(t, err, "raw()")
			assert.Zero(t, got)
		})

		t.Run("閉じていない HTML コメントの退避行", func(t *testing.T) {
			t.Parallel()

			got, err := Strip(doc("# m:replace-begin", "# m:replace-with", "<!-- = unclosed", "# m:replace-end"), "m")
			require.ErrorIs(t, err, ErrNotSubstitute)
			require.ErrorContains(t, err, "unclosed")
			assert.Zero(t, got)
		})
	})
}

func Test_Keep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間の中身を残し、印の行だけを落とす", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("a", "# m:begin", "b", "# m:end", "c"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("a", "b", "c"), got.Content)
			assert.Equal(t, 2, got.Removed)
		})

		t.Run("置換は有効側を残し、退避コメントを落とす", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("# m:replace-begin", "A", "# m:replace-with", "# = B", "# m:replace-end"), "m")
			require.NoError(t, err)
			assert.Equal(t, "A", got.Content)
			assert.Equal(t, 4, got.Removed)
		})

		t.Run("落とす退避側の行の形は確かめない", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("# m:replace-begin", "A", "# m:replace-with", "B", "# m:replace-end"), "m")
			require.NoError(t, err)
			assert.Equal(t, "A", got.Content)
		})

		t.Run("コメントの行の印は、行の残りごと落とす", func(t *testing.T) {
			t.Parallel()

			got, err := Keep("  lang: \"ja\", // m:line 説明", "m")
			require.NoError(t, err)
			assert.Equal(t, "  lang: \"ja\",", got.Content)
			assert.Equal(t, 0, got.Removed)
		})

		t.Run("HTML コメントの行の印は、その範囲だけを抜く", func(t *testing.T) {
			t.Parallel()

			got, err := Keep("| x | 説明。 <!-- m:line --> |", "m")
			require.NoError(t, err)
			assert.Equal(t, "| x | 説明。 |", got.Content)
		})

		t.Run("入れ子の区間も中身を残す", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("# m:begin", "a", "# m:begin", "b", "# m:end", "# m:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("a", "b"), got.Content)
		})

		t.Run("区間の中の行の印は、そのまま残す", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("# m:begin", "a # m:line", "# m:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, "a # m:line", got.Content)
		})

		t.Run("別名の印には反応しない", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("a", "# other:begin", "b", "# other:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("a", "# other:begin", "b", "# other:end"), got.Content)
			assert.Equal(t, 0, got.Removed)
		})

		t.Run("印を落とした継ぎ目の、重なった空行を 1 つにする", func(t *testing.T) {
			t.Parallel()

			got, err := Keep(doc("a", "", "# m:begin", "", "b", "# m:end"), "m")
			require.NoError(t, err)
			assert.Equal(t, doc("a", "", "b"), got.Content)
			assert.Equal(t, 3, got.Removed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない区間を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Keep(doc("# m:begin", "a"), "m")
			require.ErrorIs(t, err, ErrBlockNotEnded)
		})

		t.Run("閉じていない置換を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Keep(doc("# m:replace-begin", "a", "# m:replace-with", "# = a"), "m")
			require.ErrorIs(t, err, ErrReplaceNotEnded)
		})
	})
}

func Test_convert(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の無い本文は、改行も空行も変えずに返す", func(t *testing.T) {
			t.Parallel()

			content := "\n\na\r\n\n\n> b\n"

			got, err := convert(content, scanner{marker: "m", patterns: compile("m")})
			require.NoError(t, err)
			assert.Equal(t, Result{Content: content}, got)
		})

		t.Run("渡した走査の向きに従う", func(t *testing.T) {
			t.Parallel()

			got, err := convert("a # m:line", scanner{marker: "m", keeping: true, patterns: compile("m")})
			require.NoError(t, err)
			assert.Equal(t, Result{Content: "a", Removed: 0}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("誤りのときは途中の本文を返さない", func(t *testing.T) {
			t.Parallel()

			got, err := convert(doc("a", "# m:end"), scanner{marker: "m", patterns: compile("m")})
			require.ErrorIs(t, err, ErrBlockNotBegun)
			assert.Zero(t, got)
		})
	})
}

func Test_compile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の種類を取り違えない", func(t *testing.T) {
			t.Parallel()

			got := compile("m")

			assert.True(t, got.blockBegin.MatchString("# m:begin"))
			assert.True(t, got.blockEnd.MatchString("// m:end"))
			assert.True(t, got.line.MatchString("x %% m:line"))
			assert.True(t, got.replaceBegin.MatchString("<!-- m:replace-begin -->"))
			assert.True(t, got.replaceWith.MatchString("# m:replace-with"))
			assert.True(t, got.replaceEnd.MatchString("# m:replace-end"))
			assert.False(t, got.blockBegin.MatchString("# m:replace-begin"))
			assert.False(t, got.blockEnd.MatchString("# m:replace-end"))
			assert.True(t, got.lineComment.MatchString("x // m:line rest"))
			assert.False(t, got.lineComment.MatchString("x <!-- m:line -->"))
			assert.True(t, got.lineHTML.MatchString("x <!-- m:line -->"))
			assert.False(t, got.lineHTML.MatchString("x // m:line"))
		})
	})
}

func Test_scanner_resolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間の外の行はそのまま残す", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			output, kept, err := scan.resolve("  text")
			require.NoError(t, err)
			assert.True(t, kept)
			assert.Equal(t, "  text", output)
		})

		t.Run("置換の有効側では、区間の印も数えずに取り除く", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: active, depth: 0}

			_, kept, err := scan.resolve("# m:begin")
			require.NoError(t, err)
			assert.False(t, kept)
			assert.Zero(t, scan.depth)
		})

		t.Run("区間の中の行は取り除く", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 1}

			_, kept, err := scan.resolve("text")
			require.NoError(t, err)
			assert.False(t, kept)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("差し替え側の退避コメントでない行は残さず失敗する", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			_, kept, err := scan.resolve("text")
			require.ErrorIs(t, err, ErrNotSubstitute)
			assert.False(t, kept)
		})
	})
}

func Test_scanner_dropLineMarker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントの印の前の空白も落とす", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m")}

			assert.Equal(t, "a", scan.dropLineMarker("a \t# m:line rest"))
		})

		t.Run("HTML コメントは後ろの本文を残す", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m")}

			assert.Equal(t, "| a |", scan.dropLineMarker("| a <!-- m:line --> |"))
		})

		t.Run("HTML コメントは最初の 1 つだけを抜く", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m")}

			assert.Equal(t, "a b <!-- m:line -->", scan.dropLineMarker("a <!-- m:line --> b <!-- m:line -->"))
		})

		t.Run("コメント記号と印の間が全角の空白なら、行を変えない", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m")}

			assert.Equal(t, "a //　m:line", scan.dropLineMarker("a //　m:line"))
		})
	})
}

func Test_scanner_replaceMarker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始まり・切り替え・終わりの順に状態を進める", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			matched, err := scan.replaceMarker("# m:replace-begin")
			require.NoError(t, err)
			assert.True(t, matched)
			assert.Equal(t, active, scan.replace)

			matched, err = scan.replaceMarker("# m:replace-with")
			require.NoError(t, err)
			assert.True(t, matched)
			assert.Equal(t, substitute, scan.replace)

			matched, err = scan.replaceMarker("# m:replace-end")
			require.NoError(t, err)
			assert.True(t, matched)
			assert.Equal(t, outside, scan.replace)
		})

		t.Run("印の無い行では状態を変えない", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: active, depth: 0}

			matched, err := scan.replaceMarker("text")
			require.NoError(t, err)
			assert.False(t, matched)
			assert.Equal(t, active, scan.replace)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("差し替え側に入った後の、2 度目の切り替えを拒む", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			_, err := scan.replaceMarker("# m:replace-with")
			require.ErrorIs(t, err, ErrReplaceNotBegun)
		})
	})
}

func Test_scanner_blockMarker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始まりで深くし、終わりで浅くする", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			matched, err := scan.blockMarker("# m:begin")
			require.NoError(t, err)
			assert.True(t, matched)
			assert.Equal(t, 1, scan.depth)

			matched, err = scan.blockMarker("# m:end")
			require.NoError(t, err)
			assert.True(t, matched)
			assert.Zero(t, scan.depth)
		})

		t.Run("印の無い行では深さを変えない", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 1}

			matched, err := scan.blockMarker("text")
			require.NoError(t, err)
			assert.False(t, matched)
			assert.Equal(t, 1, scan.depth)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始まりの無い終わりを拒む", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			_, err := scan.blockMarker("# m:end")
			require.ErrorIs(t, err, ErrBlockNotBegun)
		})
	})
}

func Test_scanner_uncomment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("字下げを保つ", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			got, err := scan.uncomment("\t <!-- = nested -->")
			require.NoError(t, err)
			assert.Equal(t, "\t nested", got)
		})

		t.Run("行コメントでは行末の空白を保つ", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			got, err := scan.uncomment("// = break here  ")
			require.NoError(t, err)
			assert.Equal(t, "break here  ", got)
		})

		t.Run("等号の後ろの空白は 1 つだけ落とす", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			got, err := scan.uncomment("# =   indented")
			require.NoError(t, err)
			assert.Equal(t, "  indented", got)
		})

		t.Run("中身の無い行コメントは空行に戻す", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			got, err := scan.uncomment("# =")
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CRLF の行を拒む", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			_, err := scan.uncomment("# = text\r")
			require.ErrorIs(t, err, ErrNotSubstitute)
		})
	})
}

func Test_scanner_finish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて閉じていれば成功する", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			require.NoError(t, scan.finish())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間が開いている", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 1}

			require.ErrorIs(t, scan.finish(), ErrBlockNotEnded)
		})

		t.Run("置換が開いている", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: substitute, depth: 0}

			require.ErrorIs(t, scan.finish(), ErrReplaceNotEnded)
		})
	})
}

func Test_scanner_unmatched(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見つけた印と足りない印を、名前つきで伝える", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			err := scan.unmatched(ErrBlockNotEnded, "begin", "end")
			require.EqualError(t, err, "m:begin に対応する m:end が見つかりません。")
			require.ErrorIs(t, err, ErrBlockNotEnded)
		})
	})
}

func Test_scanner_fail(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き方の誤りとして見分けられる", func(t *testing.T) {
			t.Parallel()

			scan := scanner{marker: "m", patterns: compile("m"), replace: outside, depth: 0}

			var syntax *SyntaxError

			err := scan.fail(ErrNestedReplace, "message")
			require.ErrorAs(t, err, &syntax)
			require.ErrorIs(t, err, ErrNestedReplace)
			assert.Equal(t, "message", syntax.Error())
		})
	})
}

func Test_sink_cut(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り除いた行を数え、継ぎ目として覚える", func(t *testing.T) {
			t.Parallel()

			var s sink

			s.cut()
			assert.Equal(t, sink{removed: 1, cutJustBefore: true}, s)
		})
	})
}

func Test_sink_keep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("継ぎ目でなければ、続く空行も残す", func(t *testing.T) {
			t.Parallel()

			s := sink{out: []string{"a", ""}}

			s.keep("")
			assert.Equal(t, sink{out: []string{"a", "", ""}}, s)
		})

		t.Run("継ぎ目の空行は、次に残す行まで落とし続ける", func(t *testing.T) {
			t.Parallel()

			s := sink{out: []string{"a", ""}, cutJustBefore: true}

			s.keep("")
			s.keep(" \t")
			s.keep("b")
			assert.Equal(t, sink{out: []string{"a", "", "b"}, removed: 2}, s)
		})

		t.Run("字下げした引用どうしの間も、引用の段落区切りにする", func(t *testing.T) {
			t.Parallel()

			s := sink{out: []string{"  > a", ""}, cutJustBefore: true}

			s.keep("  > b")
			assert.Equal(t, sink{out: []string{"  > a", ">", "  > b"}}, s)
		})
	})
}

func Test_sink_last(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後ろから数えた行を返し、足りなければ空を返す", func(t *testing.T) {
			t.Parallel()

			s := sink{out: []string{"a", "b"}}

			assert.Equal(t, "b", s.last(1))
			assert.Equal(t, "a", s.last(2))
			assert.Empty(t, s.last(3))
		})
	})
}
