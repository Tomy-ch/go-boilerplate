package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const commentStep = "      - uses: ./.github/actions/upsert-pr-comment"

func scanLines(t *testing.T, lines ...string) scan {
	t.Helper()

	got, err := scanWorkflow(workflow.File{Path: "w.yaml", Source: strings.Join(lines, "\n")})
	require.NoError(t, err)

	return got
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメント投稿ジョブが secret を持たなければ違反にしない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "      - run: echo ok")

			assert.Equal(t, scan{jobs: 1}, got)
		})

		t.Run("コメント投稿アクションを使わないジョブの secret は見ない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", "      - run: echo ${{ secrets.NPM_TOKEN }}")

			assert.Equal(t, scan{}, got)
		})

		t.Run("コメント投稿ジョブが無ければワークフロー全体の env も見ない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "env:", "  T: ${{ secrets.NPM_TOKEN }}", "jobs:", "  a:", "    steps:", "      - run: x")

			assert.Empty(t, got.findings)
		})

		t.Run("許可された GITHUB_TOKEN は違反にしない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "        token: ${{ secrets.GITHUB_TOKEN }}")

			assert.Empty(t, got.findings)
		})

		t.Run("検査したコメント投稿ジョブの数を数える", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "  b:", "    steps:", commentStep)

			assert.Equal(t, 2, got.jobs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメント投稿ジョブ本文の secret を、ファイル名と行番号とジョブ id 付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "        token: ${{ secrets.NPM_TOKEN }}")

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 5, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ジョブ `a` は")
			assert.Contains(t, got.findings[0].Message, "`secrets.NPM_TOKEN`")
		})

		t.Run("ワークフロー全体の env はジョブへ届くものとして別の文言で挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "env:", "  T: ${{ secrets.NPM_TOKEN }}", "jobs:", "  a:", "    steps:", commentStep)

			require.Len(t, got.findings, 1)
			assert.Equal(t, 2, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ワークフロー全体に及ぶ `secrets.NPM_TOKEN`")
		})

		t.Run("jobs: を読めなければ違反ゼロではなく失敗を返す", func(t *testing.T) {
			t.Parallel()

			_, err := scanWorkflow(workflow.File{Path: "w.yaml", Source: "name: X\non: push"})

			require.ErrorIs(t, err, workflow.ErrNoJobs)
		})
	})
}

func Test_findSecrets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照ごとに、行番号と組んだ文を持つ違反を返す", func(t *testing.T) {
			t.Parallel()

			lines := []workflow.Line{{Number: 3, Text: "x"}, {Number: 4, Text: "${{ secrets.A }} ${{ toJSON(secrets) }}"}}
			got := findSecrets("w.yaml", lines, func(secret string) string { return "<" + secret + ">" })

			require.Len(t, got, 2)
			assert.Equal(t, 4, got[0].Line)
			assert.Equal(t, "<`secrets.A`>", got[0].Message)
			assert.Equal(t, "<`secrets` コンテキスト全体>", got[1].Message)
		})
	})
}

func Test_usesCommentAction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR コメント投稿アクションを使うジョブを見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, usesCommentAction(workflow.Job{Lines: []workflow.Line{{Number: 4, Text: commentStep}}}))
		})

		t.Run("使っていないジョブを対象外にする", func(t *testing.T) {
			t.Parallel()

			job := workflow.Job{Lines: []workflow.Line{{Number: 4, Text: "      - uses: actions/checkout@v7"}}}

			assert.False(t, usesCommentAction(job))
		})
	})
}

func Test_secretReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の中の secrets 参照を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"NPM_TOKEN"}, secretReferences("  token: ${{ secrets.NPM_TOKEN }}"))
		})

		t.Run("添字表記の参照も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"NPM_TOKEN"}, secretReferences("  token: ${{ secrets['NPM_TOKEN'] }}"))
		})

		t.Run("コンテキスト全体の参照は名前なしで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{""}, secretReferences("  all: ${{ toJSON(secrets) }}"))
		})

		t.Run("1 行に複数の参照があれば全て返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"A", "B"}, secretReferences("  x: ${{ secrets.A }}${{ secrets.B }}"))
		})

		t.Run("1 つの式に複数の参照があれば全て返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"A", "B"}, secretReferences("  x: ${{ secrets.A || secrets.B }}"))
		})

		t.Run("GITHUB_TOKEN は投稿に必要なので許可する", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  github-token: ${{ secrets.GITHUB_TOKEN }}"))
		})

		t.Run("式の外に現れる secrets という語に反応しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  # secrets.NPM_TOKEN を渡してはいけない"))
		})

		t.Run("secret を含まない行は空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  runs-on: ubuntu-latest"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数行にまたがる式でも中身を見る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"NPM_TOKEN"}, secretReferences("  x: ${{ secrets\n        .NPM_TOKEN }}"))
		})

		t.Run("閉じていない式は検査対象にしない（構文誤りは actionlint の担当）", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  x: ${{ secrets.NPM_TOKEN"))
		})

		t.Run("GITHUB_TOKEN と別 secret が同居しても別 secret だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"OTHER"}, secretReferences("  x: ${{ secrets.GITHUB_TOKEN }} ${{ secrets.OTHER }}"))
		})

		t.Run("名前が GITHUB_TOKEN で始まるだけの secret を許可しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"GITHUB_TOKEN_2"}, secretReferences("  x: ${{ secrets.GITHUB_TOKEN_2 }}"))
		})

		t.Run("接頭辞が一致するだけの語を secrets 参照にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  x: ${{ mysecrets.TOKEN }}"))
		})
	})
}

func Test_secretName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("属性の形と、2 種類の引用符の添字の形を読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName(" . A }}"))
			assert.Equal(t, "A", secretName("[ 'A' ]"))
			assert.Equal(t, "A", secretName(`["A"]`))
		})

		t.Run("全角の空白を挟んだ名前も読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName("\u3000.\u3000A"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が続かなければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretName(") || x.A"))
		})
	})
}

func Test_describeSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前がある参照はコード表記で示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "`secrets.NPM_TOKEN`", describeSecret("NPM_TOKEN"))
		})

		t.Run("名前が無い参照はコンテキスト全体として示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "`secrets` コンテキスト全体", describeSecret(""))
		})
	})
}
