package main

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	usesLine     = "        uses: ./.github/actions/upsert-pr-comment"
	interpolated = "          echo \"`${value}`\""
)

// passThrough は、本文をそのまま渡す呼び出しを 1 つ持つ行を返す。
func passThrough() []string {
	return []string{"      - name: comment", usesLine, "        with:", "          marker: x"}
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ空の一覧を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, scanWorkflow("w.yaml", []string{"          echo hello"}, nil))
		})

		t.Run("素通し呼び出しが無ければ span を検査しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, scanWorkflow("w.yaml", []string{interpolated}, nil))
		})

		t.Run("除外に載ったファイルは、置き場の違いに関わらず span を検査しない", func(t *testing.T) {
			t.Parallel()

			lines := append(passThrough(), interpolated)
			exclusions := []exclusion{{name: "w.yaml", reason: "#123"}}

			assert.Empty(t, scanWorkflow(".github/workflows/w.yaml", lines, exclusions))
			assert.Empty(t, scanWorkflow("w.yaml", lines, exclusions))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定長のフェンスをファイル名と行番号付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow("w.yaml", []string{"          echo '```'"}, nil)

			assert.Equal(t, []string{
				"w.yaml:1: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: echo '```'",
			}, got)
		})

		t.Run("素通し呼び出しのあるファイルの span 補間を挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow("w.yaml", append(passThrough(), interpolated), nil)

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "w.yaml:5: ")
			assert.Contains(t, got[0], "inline code span")
		})

		t.Run("除外に載っていないファイルは span を検査する", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow(
				".github/workflows/other.yaml",
				append(passThrough(), interpolated),
				[]exclusion{{name: "w.yaml", reason: "#123"}},
			)

			assert.Len(t, got, 1)
		})

		t.Run("除外に載ったファイルでも、固定長のフェンスは挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanWorkflow("w.yaml", []string{"          echo '```'"}, []exclusion{{name: "w.yaml", reason: "#123"}})

			assert.Len(t, got, 1)
		})
	})
}

func Test_extractFenceFor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関数本文を字下げを均して取り出す", func(t *testing.T) {
			t.Parallel()

			got, ok := extractFenceFor([]string{
				"          fence_for() {", "            local x=1", "          }", "          echo done",
			})

			require.True(t, ok)
			assert.Equal(t, "fence_for() {\nlocal x=1\n}", got)
		})

		t.Run("字下げだけが違う複製を同じ本文として扱う", func(t *testing.T) {
			t.Parallel()

			shallow, ok := extractFenceFor([]string{"  fence_for() {", "    local x=1", "  }"})
			require.True(t, ok)
			deep, ok := extractFenceFor([]string{"      fence_for() {", "        local x=1", "      }"})
			require.True(t, ok)

			assert.Equal(t, shallow, deep)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fence_for を持たない定義は、無いことを返す", func(t *testing.T) {
			t.Parallel()

			_, ok := extractFenceFor([]string{"  echo hi"})

			assert.False(t, ok)
		})

		t.Run("閉じられていない fence_for は、無いものとして扱う（半端な本文で突き合わせない）", func(t *testing.T) {
			t.Parallel()

			_, ok := extractFenceFor([]string{"  fence_for() {", "    local x=1"})

			assert.False(t, ok)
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭と食い違う実装を、ずれた側のファイル名で挙げる", func(t *testing.T) {
			t.Parallel()

			got := compareImplementations([]implementation{{file: "a.yaml", body: "body"}, {file: "b.yaml", body: "other"}})

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "b.yaml: fence_for の実装が a.yaml と一致しません")
		})

		t.Run("食い違う実装が複数あればすべて挙げる", func(t *testing.T) {
			t.Parallel()

			got := compareImplementations([]implementation{
				{file: "a.yaml", body: "body"}, {file: "b.yaml", body: "other"}, {file: "c.yaml", body: "another"},
			})

			assert.Len(t, got, 2)
		})
	})
}

func Test_findFixedFences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定長のフェンスを出す echo 行を行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []hit{{line: 1, text: "echo '```'"}}, findFixedFences([]string{"          echo '```'"}))
		})

		t.Run("言語指定付きのフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences([]string{"          echo \"```log\""}), 1)
		})

		t.Run("全角の空白に続くフェンスも拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findFixedFences([]string{"          echo 結果\u3000```"}), 1)
		})

		t.Run("変数でフェンス長を組む行は対象外にする", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences([]string{"          echo \"${fence}log\"", "          echo \"${x} ```\""}))
		})

		t.Run("echo 以外の行は見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences([]string{"          printf '```'"}))
		})

		t.Run("フェンスを出さない echo 行を違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFixedFences([]string{"          echo 'md-lint に違反はありません'"}))
		})
	})
}

func Test_findInterpolatedSpans(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シェル変数展開を含む span を行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			got := findInterpolatedSpans([]string{"          echo \"file: `${name}`\""})

			assert.Equal(t, []hit{{line: 1, text: "echo \"file: `${name}`\""}}, got)
		})

		t.Run("printf の変換指定を含む span も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findInterpolatedSpans([]string{"          printf 'file: `%s`\\n' \"$f\""}), 1)
		})

		t.Run("波括弧の無い変数展開も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, findInterpolatedSpans([]string{"          echo \"`$name`\""}), 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("規約そのものを説明するコメント行に反応しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans([]string{"          # `${name}` のように書いてはいけない"}))
		})

		t.Run("補間を含まない span を違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans([]string{"          echo 'see `docs/rules.md`'"}))
		})

		t.Run("改行を跨いだ 2 つのバッククォートを 1 つの span と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findInterpolatedSpans([]string{"          echo '`'", "          echo '${x}`'"}))
		})
	})
}

func Test_findLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たった行を、前後の空白を除いて 1 始まりの番号で返す", func(t *testing.T) {
			t.Parallel()

			got := findLines([]string{"a", "  b  ", "c"}, func(text string) bool { return text == "b" })

			assert.Equal(t, []hit{{line: 2, text: "b"}}, got)
		})
	})
}

func Test_hasPassThroughCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("details-summary の無い呼び出しを素通しと判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall(passThrough()))
		})

		t.Run("details-summary のある呼び出しを素通しと判定しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasPassThroughCall([]string{
				"      - name: comment",
				usesLine,
				"        with:",
				"          details-summary: 'log'",
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後続ステップの details-summary を自分のものとして拾わない", func(t *testing.T) {
			t.Parallel()

			lines := slices.Concat(passThrough(), []string{
				"      - name: fenced", usesLine, "        with:", "          details-summary: 'log'",
			})

			assert.True(t, hasPassThroughCall(lines))
		})

		t.Run("`- uses:` から書き始めたステップでも次のステップで区切る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall([]string{
				"      - uses: ./.github/actions/upsert-pr-comment",
				"        with:",
				"          marker: x",
				"      - uses: ./.github/actions/upsert-pr-comment",
				"        with:",
				"          details-summary: 'log'",
			}))
		})

		t.Run("ステップを開く `-` が上に無い呼び出しでも、後続の details-summary を自分のものにしない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasPassThroughCall([]string{
				"uses: ./.github/actions/upsert-pr-comment",
				"with:",
				"- uses: ./.github/actions/upsert-pr-comment",
				"  with:",
				"    details-summary: 'log'",
			}))
		})

		t.Run("呼び出しが無ければ素通しも無い", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasPassThroughCall([]string{"      - uses: actions/checkout@v7"}))
		})
	})
}

func Test_isFenced(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行を挟んでも同じステップの details-summary を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isFenced([]string{
				"      - name: comment",
				usesLine,
				"",
				"        with:",
				"          details-summary: 'log'",
			}, 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップより浅いキーに出たら、その先の details-summary を見ない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isFenced([]string{
				"      - name: comment",
				usesLine,
				"  other:",
				"          details-summary: 'log'",
			}, 1))
		})

		t.Run("最後まで details-summary が無ければ囲まれていない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isFenced(passThrough(), 1))
		})
	})
}

func Test_stepIndentOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上へたどり、ステップを開いた `-` の桁を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 6, stepIndentOf(passThrough(), 1))
		})

		t.Run("その行自身がステップを開いていれば、その `-` の桁を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 4, stepIndentOf([]string{"  - name: a", "    - uses: x"}, 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップを開く `-` が無ければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 0, stepIndentOf([]string{"    uses: x"}, 0))
		})
	})
}

func Test_indentOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の空白の数を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 4, indentOf("    a b "))
		})

		t.Run("ASCII でない空白も 1 文字を 1 と数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2, indentOf("\u3000 a"))
		})
	})
}

func Test_fencesBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値のある details-summary はアクションにフェンスさせる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, fencesBody("          details-summary: 'md-lint log'"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("details-summary を持たない行は false", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody("          marker: '<!-- x -->'"))
		})

		t.Run("空文字の details-summary をフェンス済みと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody("          details-summary: ''"))
			assert.False(t, fencesBody(`          details-summary: ""`))
			assert.False(t, fencesBody("          details-summary:"))
		})

		t.Run("式の details-summary は静的に空か判定できないためフェンスされない側へ倒す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, fencesBody("          details-summary: ${{ steps.x.outputs.summary }}"))
		})
	})
}
