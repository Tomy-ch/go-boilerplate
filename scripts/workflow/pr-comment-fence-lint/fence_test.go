package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const (
	usesLine     = "      - uses: ./.github/actions/upsert-pr-comment"
	interpolated = "          echo \"`${value}`\""
)

// source は、run: で shell の行を実行した後に steps の行が続く workflow を返す。shell は 5 行目から始まる。
func source(shell []string, steps ...string) string {
	lines := append([]string{"jobs:", "  a:", "    steps:", "      - run: |"}, shell...)

	return strings.Join(append(lines, steps...), "\n") + "\n"
}

func parse(t *testing.T, path, body string) workflow.File {
	t.Helper()

	file, err := workflow.Parse(path, body)
	require.NoError(t, err)

	return file
}

func step(t *testing.T, lines ...string) workflow.Step {
	t.Helper()

	return parse(t, "w.yaml", source([]string{"          x"}, lines...)).Jobs[0].Steps[1]
}

// lines は、texts を 1 行目から並べたシェルの行にして返す。
func lines(texts ...string) []workflow.TextLine {
	result := make([]workflow.TextLine, 0, len(texts))
	for i, text := range texts {
		result = append(result, workflow.TextLine{Number: i + 1, Text: text})
	}

	return result
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ空の一覧を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, scanWorkflow(parse(t, "w.yaml", source([]string{"          echo hello"}, usesLine)), nil))
		})

		t.Run("素通し呼び出しが無ければ span を検査しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, scanWorkflow(parse(t, "w.yaml", source([]string{interpolated})), nil))
		})

		t.Run("除外に載ったファイルは、置き場の違いに関わらず span を検査しない", func(t *testing.T) {
			t.Parallel()

			body := source([]string{interpolated}, usesLine)
			exclusions := []exclusion{{name: "w.yaml", reason: "#123"}}

			assert.Empty(t, scanWorkflow(parse(t, ".github/workflows/w.yaml", body), exclusions))
			assert.Empty(t, scanWorkflow(parse(t, "w.yaml", body), exclusions))
		})

		t.Run("固定長のフェンスをファイル名と行番号付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow(parse(t, "w.yaml", source([]string{"          echo '```'"})), nil)

			assert.Equal(t, []string{
				"w.yaml:5: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: echo '```'",
			}, got)
		})

		t.Run("素通し呼び出しのあるファイルの span 補間を挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow(parse(t, "w.yaml", source([]string{interpolated}, usesLine)), nil)

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "w.yaml:5: ")
			assert.Contains(t, got[0], "inline code span")
		})

		t.Run("除外に載っていないファイルは span を検査する", func(t *testing.T) {
			t.Parallel()

			file := parse(t, ".github/workflows/other.yaml", source([]string{interpolated}, usesLine))

			assert.Len(t, scanWorkflow(file, []exclusion{{name: "w.yaml", reason: "#123"}}), 1)
		})

		t.Run("除外に載ったファイルでも、固定長のフェンスは挙げる", func(t *testing.T) {
			t.Parallel()

			file := parse(t, "w.yaml", source([]string{"          echo '```'"}))

			assert.Len(t, scanWorkflow(file, []exclusion{{name: "w.yaml", reason: "#123"}}), 1)
		})

		t.Run("引用符で 1 行に書いた run: のフェンスも挙げる", func(t *testing.T) {
			t.Parallel()

			file, err := workflow.Parse("a.yaml", "jobs:\n  a:\n    steps:\n      - run: \"echo '```'\"\n")
			require.NoError(t, err)

			got := scanWorkflow(file, nil)

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "a.yaml:4: 固定長のフェンスを出力しています")
		})

		t.Run("名前の後ろに uses: を書いた素通し呼び出しのファイルも、span を検査する", func(t *testing.T) {
			t.Parallel()

			file := parse(t, "w.yaml", source([]string{interpolated}, "      - name: Comment", "        uses: ./.github/actions/upsert-pr-comment"))

			assert.Len(t, scanWorkflow(file, nil), 1)
		})
	})
}

func Test_extractFenceFors(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関数本文を字下げを均して取り出す", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("          fence_for() {", "            local x=1", "          }", "          echo done"))

			require.NoError(t, err)
			assert.Equal(t, []string{"fence_for() {\nlocal x=1\n}"}, got)
		})

		t.Run("宣言の空白が違う書き方も、同じ形にそろえて取り出す", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("fence_for ( )  { ", "}"))

			require.NoError(t, err)
			assert.Equal(t, []string{"fence_for() {\n}"}, got)
		})

		t.Run("function で始める宣言も取り出す", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("function fence_for {", "}", "function fence_for() {", "}"))

			require.NoError(t, err)
			assert.Equal(t, []string{"fence_for() {\n}", "fence_for() {\n}"}, got)
		})

		t.Run("1 つのファイルに複数あれば、すべて取り出す", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("fence_for() {", "a", "}", "fence_for() {", "b", "}"))

			require.NoError(t, err)
			assert.Equal(t, []string{"fence_for() {\na\n}", "fence_for() {\nb\n}"}, got)
		})

		t.Run("fence_for を呼ぶだけの行や、名前の続く関数を宣言と見なさない", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("  fence=\"$(fence_for \"$body\")\"", "  fence_for \"$body\"", "  fence_format() {", "  }", "function fence_format() {", "}"))

			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("中の } の後ろまで本体として読む", func(t *testing.T) {
			t.Parallel()

			got, err := extractFenceFors(lines("fence_for() {", "{", "a", "}", "b", "}"))

			require.NoError(t, err)
			assert.Equal(t, []string{"fence_for() {\n{\na\n}\nb\n}"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じられていない宣言を、無いものとして扱わず、行を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := extractFenceFors(lines("  echo", "  fence_for() {", "    local x=1"))

			require.ErrorIs(t, err, errFenceFor)
			require.ErrorContains(t, err, "2 行目")
		})

		t.Run("1 行で書いた宣言は、本体を突き合わせられないので失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := extractFenceFors(lines("fence_for() { echo x; }", "}"))

			require.ErrorIs(t, err, errFenceFor)
		})

		t.Run("`{` を次の行に書いた宣言は、本体を突き合わせられないので失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := extractFenceFors(lines("fence_for()", "{", "}"))

			require.ErrorIs(t, err, errFenceFor)
		})
	})
}

func Test_functionBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対になる } の手前までを、字下げを除いて返す", func(t *testing.T) {
			t.Parallel()

			got, closed := functionBody(lines("  a", "}", "b"))

			assert.True(t, closed)
			assert.Equal(t, []string{"a"}, got)
		})

		t.Run("中にある { と } の組では終わらない", func(t *testing.T) {
			t.Parallel()

			got, closed := functionBody(lines("if x; then {", "a", "}; fi", "b", "}"))

			assert.True(t, closed)
			assert.Equal(t, []string{"if x; then {", "a", "}; fi", "b"}, got)
		})

		t.Run("対になる } の後ろに続きがあれば、閉じたと見なさない", func(t *testing.T) {
			t.Parallel()

			_, closed := functionBody(lines("a", "} >&2"))

			assert.False(t, closed)
		})

		t.Run("対になる } が無ければ、閉じたと見なさない", func(t *testing.T) {
			t.Parallel()

			_, closed := functionBody(lines("a"))

			assert.False(t, closed)
		})
	})
}

func Test_scriptsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップごとの run: を、元の行番号と一緒に返す", func(t *testing.T) {
			t.Parallel()

			file, err := workflow.Parse("a.yaml", "jobs:\n  a:\n    steps:\n      - run: x\n      - run: |\n          y\n")
			require.NoError(t, err)

			got := scriptsOf(file)

			require.Len(t, got, 2)
			assert.Equal(t, []workflow.TextLine{{Number: 4, Text: "x"}}, got[0])
			assert.Equal(t, workflow.TextLine{Number: 6, Text: "y"}, got[1][0])
		})
	})
}

func Test_compareImplementations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実装が全て一致すれば違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, compareImplementations([]implementation{{file: "a.yaml", body: "body"}, {file: "b.yaml", body: "body"}}))
		})

		t.Run("実装が 1 件だけなら突き合わせる相手が無く違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, compareImplementations([]implementation{{file: "a.yaml", body: "body"}}))
		})

		t.Run("実装が 1 件も無ければ違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, compareImplementations(nil))
		})

		t.Run("先頭と食い違う実装を、ずれた側のファイル名で挙げる", func(t *testing.T) {
			t.Parallel()

			got := compareImplementations([]implementation{{file: "a.yaml", body: "body"}, {file: "b.yaml", body: "other"}})

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "b.yaml: fence_for の実装が a.yaml と一致しません")
		})

		t.Run("食い違う実装が複数あればすべて挙げる", func(t *testing.T) {
			t.Parallel()

			got := compareImplementations([]implementation{
				{file: "a.yaml", body: "body"}, {file: "b.yaml", body: "other"}, {file: "c.yaml", body: "other"},
			})

			require.Len(t, got, 2)
			assert.Contains(t, got[0], "b.yaml: fence_for の実装が a.yaml と一致しません")
			assert.Contains(t, got[1], "c.yaml: fence_for の実装が a.yaml と一致しません")
		})
	})
}

func Test_findFixedFences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定長のフェンスを出す echo 行を行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []workflow.TextLine{{Number: 1, Text: "echo '```'"}}, findFixedFences(lines("          echo '```'")))
		})

		t.Run("バッククォート 2 個は、フェンスにならないので拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences(lines("          echo '``'")))
		})

		t.Run("言語指定付きのフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences(lines("          echo \"```log\"")), 1)
		})

		t.Run("全角の空白に続くフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences(lines("          echo 結果\u3000```")), 1)
		})

		t.Run("変数でフェンス長を組む行は対象外にする", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences(lines("          echo \"${fence}log\"", "          echo \"${x} ```\"")))
		})

		t.Run("出力しない行は見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences(lines("          fence='```'")))
		})

		t.Run("フェンスを出さない echo 行を違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences(lines("          echo 'md-lint に違反はありません'")))
		})

		t.Run("リダイレクトの前にあるフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences(lines("echo '```text' >> \"$body\"")), 1)
		})

		t.Run("printf で出すフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences(lines("printf '```\\n'")), 1)
		})

		t.Run("同じ行のほかのコマンドの後ろにある echo も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences(lines("{ echo '```'; cat x; }")), 1)
		})
	})
}

func Test_findInterpolatedSpans(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シェル変数展開を含む span を行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			got := findInterpolatedSpans(lines("          echo \"file: `${name}`\""))

			assert.Equal(t, []workflow.TextLine{{Number: 1, Text: "echo \"file: `${name}`\""}}, got)
		})

		t.Run("printf の変換指定を含む span も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findInterpolatedSpans(lines("          printf 'file: `%s`\\n' \"$f\"")), 1)
		})

		t.Run("波括弧の無い変数展開も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findInterpolatedSpans(lines("          echo \"`$name`\"")), 1)
		})

		t.Run("規約そのものを説明するコメント行に反応しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans(lines("          # `${name}` のように書いてはいけない")))
		})

		t.Run("補間を含まない span を違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans(lines("          echo 'see `docs/rules.md`'")))
		})

		t.Run("改行を跨いだ 2 つのバッククォートを 1 つの span と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans(lines("          echo '`'", "          echo '${x}`'")))
		})
	})
}

func Test_findLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たった行を、前後の空白を除いて 1 始まりの番号で返す", func(t *testing.T) {
			t.Parallel()

			got := findLines(lines("a", "  b  ", "c"), func(text string) bool { return text == "b" })

			assert.Equal(t, []workflow.TextLine{{Number: 2, Text: "b"}}, got)
		})
	})
}

func Test_hasPassThroughCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("details-summary の無い呼び出しを素通しと判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall(parse(t, "w.yaml", source(nil, usesLine, "        with:", "          marker: x"))))
		})

		t.Run("details-summary のある呼び出しを素通しと判定しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasPassThroughCall(parse(t, "w.yaml", source(nil, usesLine, "        with:", "          details-summary: log"))))
		})

		t.Run("後続ステップの details-summary を自分のものとして拾わない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall(parse(t, "w.yaml", source(nil,
				usesLine, "        with:", "          marker: x", usesLine, "        with:", "          details-summary: log",
			))))
		})

		t.Run("先の呼び出しが囲まれていても、後続の素通しを見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall(parse(t, "w.yaml", source(nil,
				usesLine, "        with:", "          details-summary: log", usesLine, "        with:", "          marker: x",
			))))
		})

		t.Run("2 つ目のジョブの素通しも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall(parse(t, "w.yaml", source(nil, "  b:", "    steps:", usesLine))))
		})

		t.Run("呼び出しが無ければ素通しも無い", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasPassThroughCall(parse(t, "w.yaml", source(nil, "      - uses: actions/checkout@v7"))))
		})
	})
}

func Test_fencesBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値のある details-summary はアクションにフェンスさせる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, fencesBody(step(t, usesLine, "        with:", "          details-summary: 'md-lint log'")))
		})

		t.Run("uses: より前に書いた details-summary も読む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, fencesBody(step(t,
				"      - with:", "          details-summary: log", "        uses: ./.github/actions/upsert-pr-comment")))
		})

		t.Run("details-summary が無ければ、囲まれない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          marker: x")))
		})

		t.Run("単引用符の空文字は、囲まれない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          details-summary: ''")))
		})

		t.Run("二重引用符の空文字は、囲まれない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          details-summary: \"\"")))
		})

		t.Run("値の無い details-summary は、囲まれない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          details-summary:")))
		})

		t.Run("空文字の後ろの行末コメントを、値と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          details-summary: '' # 本文をそのまま使う")))
		})

		t.Run("式の details-summary は静的に空か判定できないため、囲まれない側へ倒す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody(step(t, usesLine, "        with:", "          details-summary: ${{ steps.x.outputs.summary }}")))
		})
	})
}
