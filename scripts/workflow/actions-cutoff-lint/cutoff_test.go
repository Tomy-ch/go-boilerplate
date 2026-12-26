package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const (
	commentStep = "      - uses: ./.github/actions/upsert-pr-comment"
	goodIf      = "        if: always()"
	goodTitle   = "          title: \"${{ steps.x.outputs.title || '## ⚠️ X: CUT OFF (no result produced)' }}\""
)

// healthy は、違反の出ない最小の workflow に extra の行を足した本文を返す。
func healthy(extra ...string) string {
	return strings.Join(append([]string{
		"jobs:", "  a:", "    timeout-minutes: 10", "    steps:", commentStep, goodIf, "        with:", goodTitle,
	}, extra...), "\n")
}

func scanLines(t *testing.T, lines ...string) scan {
	t.Helper()

	file, err := workflow.Parse("w.yaml", strings.Join(lines, "\n"))
	require.NoError(t, err)

	return scanWorkflow(file)
}

// step は、lines からなるステップを返す。先頭は 4 行目。
func step(t *testing.T, lines ...string) workflow.Step {
	t.Helper()

	file, err := workflow.Parse("w.yaml", strings.Join(append([]string{"jobs:", "  a:", "    steps:"}, lines...), "\n"))
	require.NoError(t, err)
	require.Len(t, file.Jobs[0].Steps, 1)

	return file.Jobs[0].Steps[0]
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("timeout と if と title が揃っていれば違反にせず、検査した数を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, scan{jobs: 1, steps: 1}, scanLines(t, healthy()))
		})

		t.Run("再利用ワークフロー呼び出しのジョブは timeout の検査から外す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, scan{}, scanLines(t, "jobs:", "  a:", "    uses: ./.github/workflows/reusable.yaml"))
		})

		t.Run("コメント投稿を呼ばないステップは if / title を要求しない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: 10", "    steps:", "      - run: echo ok")

			assert.Equal(t, scan{jobs: 1}, got)
		})

		t.Run("timeout-minutes の無いジョブをジョブ見出しの行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, goodIf, "        with:", goodTitle)

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 2, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "timeout-minutes がありません")
		})

		t.Run("ステップの timeout-minutes をジョブのものと見なさない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", "      - run: x", "        timeout-minutes: 10")

			require.Len(t, got.findings, 1)
			assert.Contains(t, got.findings[0].Message, "timeout-minutes がありません")
		})

		t.Run("値の無い timeout-minutes を設定済みと見なさない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: # 未定")

			require.Len(t, got.findings, 1)
			assert.Contains(t, got.findings[0].Message, "timeout-minutes がありません")
		})

		t.Run("字下げが 4 桁のジョブも検査する", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "    a:", "        steps:", "            - uses: ./.github/actions/upsert-pr-comment")

			assert.Equal(t, 1, got.jobs)
			assert.Equal(t, 1, got.steps)
			assert.Len(t, got.findings, 3)
		})

		t.Run("パスの末尾に / を付けた呼び出しも検査する", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: 10", "    steps:", commentStep+"/", goodIf)

			assert.Equal(t, 1, got.steps)
			require.Len(t, got.findings, 1)
			assert.Contains(t, got.findings[0].Message, "title: がありません")
		})

		t.Run("コメント投稿ステップの違反を、ファイルとジョブ id 付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t,
				"jobs:", "  a:", "    timeout-minutes: 10", "    steps:", commentStep, "        if: failure()", "        with:", goodTitle)

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 6, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ジョブ `a` の ./.github/actions/upsert-pr-comment ステップの if: が打ち切りに到達しません")
		})

		t.Run("名前の後ろに uses: を書いた投稿ステップも検査する", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    timeout-minutes: 10", "    steps:",
				"      - name: Comment", "        uses: ./.github/actions/upsert-pr-comment")

			assert.Equal(t, 1, got.steps)
			assert.Len(t, got.findings, 2)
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

		t.Run("折り返して書いた if: も読む", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t,
				commentStep, "        if: >-", "          always() &&", "          github.event_name == 'pull_request'", "        with:", goodTitle))

			assert.Empty(t, got)
		})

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

			got := checkCommentStep("w.yaml", "a", step(t, commentStep, goodIf, "        with:", "          title: '## 結果'"))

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

		t.Run("行末コメントの中の always() と CUT OFF (no result produced) を、値として数えない", func(t *testing.T) {
			t.Parallel()

			got := checkCommentStep("w.yaml", "a", step(t,
				commentStep, "        if: failure() # always()", "        with:", "          title: X # CUT OFF (no result produced)"))

			require.Len(t, got, 2)
			assert.Equal(t, 5, got[0].Line)
			assert.Contains(t, got[0].Message, "打ち切りに到達しません")
			assert.Equal(t, 7, got[1].Line)
			assert.Contains(t, got[1].Message, "打ち切り時の見出しがありません")
		})
	})
}

func Test_reachesCutOff(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("always() を到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCutOff("always() && x"))
		})

		t.Run("cancelled() を到達と見なす", func(t *testing.T) { //nolint:misspell // GitHub の関数名
			t.Parallel()

			assert.True(t, reachesCutOff("cancelled()")) //nolint:misspell // GitHub の関数名
		})

		t.Run("空白入りの呼び出しも到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCutOff("always( )"))
		})

		t.Run("大文字で書いた呼び出しも到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCutOff("Always()"))
		})

		t.Run("ドットの後ろの always() も到達と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, reachesCutOff("steps.always()"))
		})

		t.Run("failure() は打ち切りで false になるため到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCutOff("failure()"))
		})

		t.Run("success() だけの条件を到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCutOff("success() && github.event_name == 'pull_request'"))
		})

		t.Run("条件を書かない（暗黙の success()）形を到達と見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCutOff(""))
		})

		t.Run("接尾辞が一致するだけの識別子を関数呼び出しと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCutOff("notalways()"))
		})

		t.Run("文字列の中の always() を、呼び出しと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, reachesCutOff("github.event_name == 'always()'"))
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

		t.Run("打ち切り時の見出しを持たない title を弾く", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("${{ steps.x.outputs.title }}"))
		})

		t.Run("大文字小文字の違う表記を通さない（見出しの文言を揺らさない）", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("## cut off"))
		})

		t.Run("CUT OFF だけの見出しは、アクションが後で消さないので認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("${{ steps.x.outputs.title || '## X: CUT OFF' }}"))
		})

		t.Run("式を使わずに書いた見出しも通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasCutOffHeading("## X: CUT OFF (no result produced)"))
		})

		t.Run("## で始まらない文言は、アクションが見出しと見なさないので認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("CUT OFF (no result produced)"))
		})

		t.Run("別の文字列の ## を、打ち切りの見出しのものと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("${{ x && '## ok' || 'CUT OFF (no result produced)' }}"))
		})

		t.Run("式の前に文字があれば、投稿される見出しが ## で始まらないので認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasCutOffHeading("CI ${{ steps.x.outputs.title || '## X: CUT OFF (no result produced)' }}"))
		})

		t.Run("引用符を含む見出しも通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasCutOffHeading("## Owner's X: CUT OFF (no result produced)"))
			assert.True(t, hasCutOffHeading("${{ x || '## Owner''s X: CUT OFF (no result produced)' }}"))
		})

		t.Run("式の中で、見出しの前にほかの文字列があっても通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasCutOffHeading("${{ x == '' && '## X: CUT OFF (no result produced)' || y }}"))
		})
	})
}

func Test_cutOffHeading(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("投稿のアクションが、打ち切りのコメントを見分ける文字列と同じ", func(t *testing.T) {
			t.Parallel()

			action, err := os.ReadFile("../../../.github/actions/upsert-pr-comment/action.yaml")
			require.NoError(t, err)

			assert.Contains(t, string(action), "headingLine.includes('"+cutOffHeading+"')")
		})
	})
}
