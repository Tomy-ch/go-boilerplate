package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const (
	commentStep = "      - uses: ./.github/actions/upsert-pr-comment"
	goodIf      = "        if: always()"
	goodTitle   = "          title: ${{ steps.x.outputs.title || '## ⚠️ X: CUT OFF (no result produced)' }}"
)

// healthy は、違反の出ない最小の workflow に extra の行を足した本文を返す。
func healthy(extra ...string) string {
	return strings.Join(append([]string{
		"jobs:", "  a:", "    timeout-minutes: 10", "    steps:", commentStep, goodIf, "        with:", goodTitle,
	}, extra...), "\n")
}

func scanLines(t *testing.T, lines ...string) scan {
	t.Helper()

	got, err := scanWorkflow(workflow.File{Path: "w.yaml", Source: strings.Join(lines, "\n")})
	require.NoError(t, err)

	return got
}

// job は、lines を本文に持つ job a を返す。本文は 3 行目から始まる。
func job(t *testing.T, lines ...string) workflow.Job {
	t.Helper()

	split, err := workflow.SplitJobs(strings.Join(append([]string{"jobs:", "  a:"}, lines...), "\n"))
	require.NoError(t, err)
	require.Len(t, split.Jobs, 1)

	return split.Jobs[0]
}

// step は、lines からなるステップを返す。先頭は 4 行目。
func step(t *testing.T, lines ...string) workflow.Step {
	t.Helper()

	steps := workflow.SplitSteps(job(t, append([]string{"    steps:"}, lines...)...))
	require.Len(t, steps, 1)

	return steps[0]
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("timeout と if と title が揃っていれば違反にせず、検査した数を数える", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, healthy())

			assert.Equal(t, scan{jobs: 1, steps: 1}, got)
		})

		t.Run("再利用ワークフロー呼び出しのジョブは timeout の検査から外す", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    uses: ./.github/workflows/reusable.yaml")

			assert.Equal(t, scan{}, got)
		})

		t.Run("コメント投稿を呼ばないステップは if / title を要求しない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: 10", "    steps:", "      - run: echo ok")

			assert.Equal(t, scan{jobs: 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("timeout-minutes の無いジョブをジョブ見出しの行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, goodIf, "        with:", goodTitle)

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 2, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "timeout-minutes がありません")
		})

		t.Run("コメント投稿ステップの違反も、ジョブ id 付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: 10", "    steps:", commentStep, "        with:", goodTitle)

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 5, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ジョブ `a` の ./.github/actions/upsert-pr-comment ステップに if: がありません")
		})

		t.Run("jobs: を読めなければ違反ゼロではなく失敗を返す", func(t *testing.T) {
			t.Parallel()

			_, err := scanWorkflow(workflow.File{Path: "w.yaml", Source: "name: X\non: push"})

			require.ErrorIs(t, err, workflow.ErrNoJobs)
		})
	})
}

func Test_checkCommentStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("if: と title: が揃っていれば違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkCommentStep("w.yaml", "a", step(t, commentStep, goodIf, "        with:", goodTitle)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("if: の無いステップをステップ先頭の行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t, commentStep, "        with:", goodTitle))

			require.Len(t, got, 1)
			assert.Equal(t, 4, got[0].Line)
			assert.Contains(t, got[0].Message, "if: がありません")
		})

		t.Run("打ち切りに到達しない if: を if: の行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t, commentStep, "        if: failure()", "        with:", goodTitle))

			require.Len(t, got, 1)
			assert.Equal(t, 5, got[0].Line)
			assert.Contains(t, got[0].Message, "打ち切りに到達しません")
		})

		t.Run("title: の無いステップをステップ先頭の行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t, commentStep, goodIf))

			require.Len(t, got, 1)
			assert.Equal(t, 4, got[0].Line)
			assert.Contains(t, got[0].Message, "title: がありません")
		})

		t.Run("打ち切り見出しの無い title: を title: の行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t, commentStep, goodIf, "        with:", "          title: ## 結果"))

			require.Len(t, got, 1)
			assert.Equal(t, 7, got[0].Line)
			assert.Contains(t, got[0].Message, "打ち切り時の見出しがありません")
		})

		t.Run("同じステップの if: と title: の欠落を両方とも挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t, commentStep))

			require.Len(t, got, 2)
			assert.Contains(t, got[0].Message, "if: がありません")
			assert.Contains(t, got[1].Message, "title: がありません")
		})
	})
}

func Test_callsReusableWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブ直下の uses: を呼び出しジョブと判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, callsReusableWorkflow(job(t, "    uses: ./.github/workflows/x.yaml")))
		})

		t.Run("ステップの uses: を呼び出しジョブと誤認しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, callsReusableWorkflow(job(t, "    steps:", "      - uses: actions/checkout@v7")))
		})
	})
}

func Test_hasJobTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブ直下の timeout-minutes を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasJobTimeout(job(t, "    timeout-minutes: 10")))
		})

		t.Run("ステップの桁に書かれた timeout-minutes をジョブのものと誤認しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasJobTimeout(job(t, "    steps:", "      - timeout-minutes: 10")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の無い timeout-minutes を設定済みと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasJobTimeout(job(t, "    timeout-minutes: ")))
		})
	})
}

func Test_callsCommentAction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ先頭キーの uses: を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, callsCommentAction(step(t, commentStep)))
		})

		t.Run("先頭キーでない位置の uses: も見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, callsCommentAction(step(t, "      - name: comment", "        uses: ./.github/actions/upsert-pr-comment")))
		})

		t.Run("別のアクションを呼ぶステップは含めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, callsCommentAction(step(t, "      - uses: actions/checkout@v7")))
		})
	})
}

func Test_anyLineMatches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行でも当たれば true を返す", func(t *testing.T) {
			t.Parallel()

			lines := []workflow.Line{{Number: 1, Text: "a"}, {Number: 2, Text: "b"}}

			assert.True(t, anyLineMatches(lines, regexp.MustCompile("b")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの行にも当たらなければ false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, anyLineMatches([]workflow.Line{{Number: 1, Text: "a"}}, regexp.MustCompile("b")))
		})
	})
}

func Test_conditionOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ行に書かれた if: を行番号付きで読む", func(t *testing.T) {
			t.Parallel()

			got, ok := conditionOf(step(t, "      - if: always()", "        uses: x"))

			require.True(t, ok)
			assert.Equal(t, located{line: 4, value: "always()"}, got)
		})

		t.Run("折り畳みスカラーの続き行を 1 つの式へ繋ぐ", func(t *testing.T) {
			t.Parallel()

			got, ok := conditionOf(step(t,
				"      - if: >-", "          always() &&", "          github.event_name == 'pull_request'", "        uses: x",
			))

			require.True(t, ok)
			assert.Equal(t, "always() && github.event_name == 'pull_request'", got.value)
		})

		t.Run("リテラルスカラーの続き行も繋ぐ", func(t *testing.T) {
			t.Parallel()

			got, ok := conditionOf(step(t, "      - if: |-", "          cancelled()", "        uses: x"))

			require.True(t, ok)
			assert.Equal(t, "cancelled()", got.value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("if: の無いステップは、無いことを返す", func(t *testing.T) {
			t.Parallel()

			_, ok := conditionOf(step(t, "      - uses: x"))

			assert.False(t, ok)
		})

		t.Run("次のキーで続き行の取り込みを止める", func(t *testing.T) {
			t.Parallel()

			got, ok := conditionOf(step(t, "      - if: >-", "          always()", "        uses: x", "        with:"))

			require.True(t, ok)
			assert.Equal(t, "always()", got.value)
		})
	})
}

func Test_titleOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("with: 配下の title: を行番号付きで読む", func(t *testing.T) {
			t.Parallel()

			got, ok := titleOf(step(t, "      - uses: x", "        with:", "          title: '## OK'"))

			require.True(t, ok)
			assert.Equal(t, located{line: 6, value: "'## OK'"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("title: の無いステップは、無いことを返す", func(t *testing.T) {
			t.Parallel()

			_, ok := titleOf(step(t, "      - uses: x", "        with:", "          marker: '<!-- x -->'"))

			assert.False(t, ok)
		})
	})
}

func Test_reachesCancelled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("always() を到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCancelled("always() && x"))
		})

		t.Run("cancelled() を到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCancelled("cancelled()"))
		})

		t.Run("空白入りの呼び出しも到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCancelled("always( )"))
		})

		t.Run("ドットの後ろの always() も到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCancelled("steps.always()"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("failure() は cancelled で false になるため到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCancelled("failure()"))
		})

		t.Run("success() だけの条件を到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCancelled("success() && github.event_name == 'pull_request'"))
		})

		t.Run("条件を書かない（暗黙の success()）形を到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCancelled(""))
		})

		t.Run("接尾辞が一致するだけの識別子を関数呼び出しと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCancelled("notcancelled()"))
		})
	})
}

func Test_hasCutOffHeading(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("打ち切り時の見出しを持つ title を通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasCutOffHeading("${{ steps.x.outputs.title || '## ⚠️ X: CUT OFF (no result produced)' }}"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("打ち切り時の見出しを持たない title を弾く", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("${{ steps.x.outputs.title }}"))
		})

		t.Run("大文字小文字の違う表記を通さない（見出しの文言を揺らさない）", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("## cut off"))
		})
	})
}
