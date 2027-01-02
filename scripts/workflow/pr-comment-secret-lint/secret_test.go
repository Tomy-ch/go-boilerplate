package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const commentStep = "      - uses: ./.github/actions/upsert-pr-comment"

func parse(t *testing.T, lines ...string) workflow.File {
	t.Helper()

	file, err := workflow.Parse("w.yaml", strings.Join(lines, "\n"))
	require.NoError(t, err)

	return file
}

func scanLines(t *testing.T, lines ...string) scan {
	t.Helper()

	return scanWorkflow(parse(t, lines...))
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

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "        with:", "          token: ${{ secrets.GITHUB_TOKEN }}")

			assert.Empty(t, got.findings)
		})

		t.Run("YAML のコメントに書かれた参照は、渡していないので見ない", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "        # ${{ secrets.NPM_TOKEN }}")

			assert.Empty(t, got.findings)
		})

		t.Run("検査したコメント投稿ジョブの数を数える", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "  b:", "    steps:", commentStep)

			assert.Equal(t, 2, got.jobs)
		})

		t.Run("コメント投稿ジョブ本文の secret を、ファイル名と行番号とジョブ id 付きで挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "        with:", "          token: ${{ secrets.NPM_TOKEN }}")

			require.Len(t, got.findings, 1)
			assert.Equal(t, "w.yaml", got.findings[0].File)
			assert.Equal(t, 6, got.findings[0].Line)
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

		t.Run("折り返して書いた値の中の secret も、参照のある行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(
				t,
				"jobs:",
				"  a:",
				"    env:",
				"      T: >-",
				"        ${{",
				"          secrets.NPM_TOKEN",
				"        }}",
				"    steps:",
				commentStep,
			)

			require.Len(t, got.findings, 1)
			assert.Equal(t, 6, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "`secrets.NPM_TOKEN`")
		})

		t.Run("字下げが 4 桁のジョブの secret も挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "    a:", "        env:", "            T: ${{ secrets.NPM_TOKEN }}",
				"        steps:", "            - uses: ./.github/actions/upsert-pr-comment")

			require.Len(t, got.findings, 1)
			assert.Equal(t, 4, got.findings[0].Line)
		})

		t.Run("ほかのジョブと共有した値の中の secret も挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  b:", "    env: &shared", "      T: ${{ secrets.NPM_TOKEN }}",
				"  a:", "    env: *shared", "    steps:", commentStep)

			require.Len(t, got.findings, 1)
			assert.Equal(t, 4, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ジョブ `a` は")
		})

		t.Run("名前の後ろに uses: を書いた投稿ステップのジョブも検査する", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", "      - name: Comment",
				"        uses: ./.github/actions/upsert-pr-comment", "        env:", "          T: ${{ secrets.NPM_TOKEN }}")

			assert.Equal(t, 1, got.jobs)
			require.Len(t, got.findings, 1)
			assert.Equal(t, 7, got.findings[0].Line)
		})

		t.Run("run: の中のシェルのコメントに書いた参照も、実行時に値へ置き換わるので挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "      - run: |", "          # ${{ secrets.NPM_TOKEN }}")

			require.Len(t, got.findings, 1)
			assert.Equal(t, 6, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "`secrets.NPM_TOKEN`")
		})

		t.Run("後のジョブに違反が無くても、先のジョブの違反を残す", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    env:", "      T: ${{ secrets.NPM_TOKEN }}", "    steps:", commentStep,
				"  b:", "    steps:", commentStep)

			assert.Equal(t, 2, got.jobs)
			require.Len(t, got.findings, 1)
			assert.Equal(t, 4, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ジョブ `a` は")
		})

		t.Run("jobs: の後ろに書いた全体の env も挙げる", func(t *testing.T) {
			t.Parallel()

			got := scanLines(t, "jobs:", "  a:", "    steps:", commentStep, "env:", "  T: ${{ secrets.NPM_TOKEN }}")

			require.Len(t, got.findings, 1)
			assert.Equal(t, 6, got.findings[0].Line)
			assert.Contains(t, got.findings[0].Message, "ワークフロー全体に及ぶ")
		})
	})
}

func Test_findSecrets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照ごとに、行番号と組んだ文を持つ違反を返す", func(t *testing.T) {
			t.Parallel()

			file := parse(t, "jobs: {a: {}}", "x: |", "  secrets", "  ${{ secrets.A }}", "  ${{ toJSON(secrets) }}")
			got := findSecrets(file, file.Root.Field("x"), func(secret string) string { return "<" + secret + ">" })

			assert.Equal(t, []lintreport.Finding{
				{File: "w.yaml", Line: 4, Message: "<`secrets.A`>"},
				{File: "w.yaml", Line: 5, Message: "<`secrets` コンテキスト全体>"},
			}, got)
		})
	})
}

func Test_usesCommentAction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR コメント投稿アクションを使うジョブを見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, usesCommentAction(parse(t, "jobs:", "  a:", "    steps:", "      - run: x", commentStep).Jobs[0]))
		})

		t.Run("使っていないジョブを対象外にする", func(t *testing.T) {
			t.Parallel()

			assert.False(t, usesCommentAction(parse(t, "jobs:", "  a:", "    steps:", "      - uses: actions/checkout@v7").Jobs[0]))
		})
	})
}

func Test_secretReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の中の secrets 参照を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "NPM_TOKEN", nth: 0}}, secretReferences("  token: ${{ secrets.NPM_TOKEN }}"))
		})

		t.Run("添字表記の参照も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "NPM_TOKEN", nth: 0}}, secretReferences("  token: ${{ secrets['NPM_TOKEN'] }}"))
		})

		t.Run("大文字で書いた参照も拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "NPM_TOKEN", nth: 0}}, secretReferences("${{ SECRETS.NPM_TOKEN }}"))
		})

		t.Run("式の外の同じ語も数えて、何番目かを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "A", nth: 1}}, secretReferences("secrets ${{ secrets.A }}"))
		})

		t.Run("コンテキスト全体の参照は名前なしで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "", nth: 0}}, secretReferences("  all: ${{ toJSON(secrets) }}"))
		})

		t.Run("1 行に複数の参照があれば全て返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "A", nth: 0}, {name: "B", nth: 1}}, secretReferences("  x: ${{ secrets.A }}${{ secrets.B }}"))
		})

		t.Run("1 つの式に複数の参照があれば全て返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "A", nth: 0}, {name: "B", nth: 1}}, secretReferences("  x: ${{ secrets.A || secrets.B }}"))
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

		t.Run("複数行にまたがる式でも中身を見る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "NPM_TOKEN", nth: 0}}, secretReferences("  x: ${{ secrets\n        .NPM_TOKEN }}"))
		})

		t.Run("閉じていない式の中の secret も返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "NPM_TOKEN"}}, secretReferences("  x: ${{ secrets.NPM_TOKEN"))
		})

		t.Run("GITHUB_TOKEN と別 secret が同居しても別 secret だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "OTHER", nth: 1}}, secretReferences("  x: ${{ secrets.GITHUB_TOKEN }} ${{ secrets.OTHER }}"))
		})

		t.Run("名前が GITHUB_TOKEN で始まるだけの secret を許可しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "GITHUB_TOKEN_2", nth: 0}}, secretReferences("  x: ${{ secrets.GITHUB_TOKEN_2 }}"))
		})

		t.Run("接頭辞が一致するだけの語を secrets 参照にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("  x: ${{ mysecrets.TOKEN }}"))
		})

		t.Run("式の中の文字列に }} があっても、その後の参照を拾う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []reference{{name: "A", nth: 0}}, secretReferences("${{ format('}}{0}', secrets.A) }}"))
		})

		t.Run("文字列の中の secrets は、参照ではないので拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, secretReferences("${{ 'secrets.A' }}"))
		})
	})
}

func Test_secretName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("属性の形を読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName(" . A }}"))
		})

		t.Run("単引用符の添字の形を読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName("[ 'A' ]"))
		})

		t.Run("二重引用符の添字の形を読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName(`["A"]`))
		})

		t.Run("全角の空白を挟んだ名前も読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "A", secretName("\u3000.\u3000A"))
		})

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
