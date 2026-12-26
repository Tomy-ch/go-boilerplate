package workflow_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

func source(lines ...string) string {
	return strings.Join(lines, "\n")
}

// split は、jobs を読める本文を切り出した結果を返す。
func split(t *testing.T, lines ...string) workflow.Split {
	t.Helper()

	got, err := workflow.SplitJobs(source(lines...))
	require.NoError(t, err)

	return got
}

// oneJob は、job a だけを持つ workflow の、その job を返す。
func oneJob(t *testing.T, lines ...string) workflow.Job {
	t.Helper()

	jobs := split(t, append([]string{"jobs:", "  a:"}, lines...)...).Jobs
	require.Len(t, jobs, 1)

	return jobs[0]
}

func jobIDs(jobs []workflow.Job) []string {
	ids := make([]string, 0, len(jobs))
	for _, job := range jobs {
		ids = append(ids, job.ID)
	}

	return ids
}

// writeWorkflow は root 配下に workflow の置き場ごとファイルを作る。
func writeWorkflow(t *testing.T, root, name, body string) {
	t.Helper()

	dir := filepath.Join(root, filepath.FromSlash(workflow.Dir))
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
}

func Test_Load(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow を名前順に読み、ほかのファイルは含めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "b.yml", "b")
			writeWorkflow(t, root, "a.yaml", "a")
			writeWorkflow(t, root, "README.md", "x")

			got, err := workflow.Load(root)

			require.NoError(t, err)
			assert.Equal(t, []workflow.File{
				{Path: ".github/workflows/a.yaml", Source: "a"},
				{Path: ".github/workflows/b.yml", Source: "b"},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が無ければ対象なしとして失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := workflow.Load(t.TempDir())

			require.ErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("置き場に workflow が 1 本も無ければ対象なしとして失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "README.md", "x")

			_, err := workflow.Load(root)

			require.ErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("置き場を一覧できなければ、対象なしと区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".github"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(root, ".github", "workflows"), []byte("x"), 0o600))

			_, err := workflow.Load(root)

			require.ErrorContains(t, err, "read .github/workflows")
			require.NotErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("読めない workflow を飛ばさず、その名前を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "a.yaml", "a")
			require.NoError(t, os.Mkdir(filepath.Join(root, ".github", "workflows", "b.yaml"), 0o750))

			_, err := workflow.Load(root)

			require.ErrorContains(t, err, "read .github/workflows/b.yaml")
		})
	})
}

func Test_SelectFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("yaml と yml の双方を選ぶ", func(t *testing.T) {
			t.Parallel()

			got := workflow.SelectFiles([]string{"a.yaml", "b.yml"}, ".github/workflows")

			assert.Equal(t, []string{".github/workflows/a.yaml", ".github/workflows/b.yml"}, got)
		})

		t.Run("読み取り順に依らず名前順へ整列する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"d/a.yaml", "d/b.yaml"}, workflow.SelectFiles([]string{"b.yaml", "a.yaml"}, "d"))
		})

		t.Run("渡されたディレクトリを前置したパスを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"some/dir/a.yaml"}, workflow.SelectFiles([]string{"a.yaml"}, "some/dir"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ワークフローでない拡張子は選ばない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, workflow.SelectFiles([]string{"README.md", "a.yaml.bak", "notes.txt"}, "d"))
		})

		t.Run("空のディレクトリは空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, workflow.SelectFiles(nil, "d"))
		})
	})
}

func Test_UsesPattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の有無に関わらず当たる", func(t *testing.T) {
			t.Parallel()

			pattern := workflow.UsesPattern(workflow.CommentAction)

			assert.Regexp(t, pattern, "        uses: ./.github/actions/upsert-pr-comment")
			assert.Regexp(t, pattern, "        uses: './.github/actions/upsert-pr-comment'")
			assert.Regexp(t, pattern, `        uses: "./.github/actions/upsert-pr-comment"`)
		})

		t.Run("行末コメント付きでも当たる", func(t *testing.T) {
			t.Parallel()

			assert.Regexp(t, workflow.UsesPattern(workflow.CommentAction), "        uses: ./.github/actions/upsert-pr-comment # 投稿")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パス中のドットを任意文字として扱わない", func(t *testing.T) {
			t.Parallel()

			assert.NotRegexp(t, workflow.UsesPattern(workflow.CommentAction), "        uses: ./Xgithub/actions/upsert-pr-comment")
		})

		t.Run("名前の続きがある別のアクションには当たらない", func(t *testing.T) {
			t.Parallel()

			assert.NotRegexp(t, workflow.UsesPattern(workflow.CommentAction), "        uses: ./.github/actions/upsert-pr-comment-v2")
		})
	})
}

func Test_StepUsesPattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ先頭とキー位置の両方に当たる", func(t *testing.T) {
			t.Parallel()

			pattern := workflow.StepUsesPattern(workflow.CommentAction)

			assert.Regexp(t, pattern, "      - uses: ./.github/actions/upsert-pr-comment")
			assert.Regexp(t, pattern, "        uses: ./.github/actions/upsert-pr-comment")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ以外の桁に当たらない", func(t *testing.T) {
			t.Parallel()

			assert.NotRegexp(t, workflow.StepUsesPattern(workflow.CommentAction), "    uses: ./.github/actions/upsert-pr-comment")
		})
	})
}

func Test_SplitJobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブ id と見出しの行番号、本文を行番号付きで取り出す", func(t *testing.T) {
			t.Parallel()

			got := split(t, "name: X", "jobs:", "  build:", "    runs-on: x")

			assert.Equal(t, []workflow.Job{
				{ID: "build", Number: 3, Lines: []workflow.Line{{Number: 4, Text: "    runs-on: x"}}},
			}, got.Jobs)
		})

		t.Run("引用符付きのジョブ id を読む", func(t *testing.T) {
			t.Parallel()

			single := split(t, "jobs:", "  'build':", "    runs-on: x")
			double := split(t, "jobs:", `  "build":`, "    runs-on: x")

			assert.Equal(t, []string{"build"}, jobIDs(single.Jobs))
			assert.Equal(t, []string{"build"}, jobIDs(double.Jobs))
		})

		t.Run("行末コメント付きのジョブ id を読む", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs:", "  build: # メイン", "    runs-on: x")

			assert.Equal(t, []string{"build"}, jobIDs(got.Jobs))
		})

		t.Run("行末コメント付きの jobs: を見つける", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs: # 一覧", "  build:", "    runs-on: x")

			assert.Equal(t, []string{"build"}, jobIDs(got.Jobs))
		})

		t.Run("複数ジョブを順に切り出す", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs:", "  a:", "    runs-on: x", "  b:", "    runs-on: y")

			assert.Equal(t, []workflow.Job{
				{ID: "a", Number: 2, Lines: []workflow.Line{{Number: 3, Text: "    runs-on: x"}}},
				{ID: "b", Number: 4, Lines: []workflow.Line{{Number: 5, Text: "    runs-on: y"}}},
			}, got.Jobs)
		})

		t.Run("jobs: より前の行を Preamble に入れる", func(t *testing.T) {
			t.Parallel()

			got := split(t, "env:", "  TOKEN: x", "jobs:", "  a:", "    runs-on: x")

			assert.Equal(t, []workflow.Line{{Number: 1, Text: "env:"}, {Number: 2, Text: "  TOKEN: x"}}, got.Preamble)
		})

		t.Run("jobs: の後ろに戻ったトップレベルキーも Preamble に入れる", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs:", "  a:", "    runs-on: x", "env:", "  TOKEN: y")

			assert.Equal(t, []workflow.Job{
				{ID: "a", Number: 2, Lines: []workflow.Line{{Number: 3, Text: "    runs-on: x"}}},
			}, got.Jobs)
			assert.Equal(t, []workflow.Line{{Number: 4, Text: "env:"}, {Number: 5, Text: "  TOKEN: y"}}, got.Preamble)
		})

		t.Run("桁 0 のコメント行では jobs: を打ち切らない", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs:", "  a:", "    runs-on: x", "# 区切り", "  b:", "    runs-on: y")

			assert.Equal(t, []string{"a", "b"}, jobIDs(got.Jobs))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("jobs: が無いことを空のジョブ列と区別する", func(t *testing.T) {
			t.Parallel()

			_, err := workflow.SplitJobs(source("name: X", "on: push"))

			require.ErrorIs(t, err, workflow.ErrNoJobs)
		})

		t.Run("改行が CRLF のファイルは、読めたことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := workflow.SplitJobs("jobs: # 一覧\r\n  a:\r\n")

			require.ErrorIs(t, err, workflow.ErrNoJobs)
		})

		t.Run("ジョブ見出しより前の行はどのジョブにも入れない", func(t *testing.T) {
			t.Parallel()

			got := split(t, "jobs:", "  # 説明だけ", "  a:", "    runs-on: x")

			assert.Equal(t, []workflow.Job{
				{ID: "a", Number: 3, Lines: []workflow.Line{{Number: 4, Text: "    runs-on: x"}}},
			}, got.Jobs)
		})

		t.Run("ジョブ id に使えない文字を含む見出しをジョブにしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, split(t, "jobs:", "  a.b:", "    runs-on: x").Jobs)
		})
	})
}

func Test_SplitSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("`- ` を境にステップを切り出す", func(t *testing.T) {
			t.Parallel()

			got := workflow.SplitSteps(oneJob(t, "    steps:", "      - uses: x", "      - run: y"))

			assert.Equal(t, []workflow.Step{
				{Number: 4, Lines: []workflow.Line{{Number: 4, Text: "      - uses: x"}}},
				{Number: 5, Lines: []workflow.Line{{Number: 5, Text: "      - run: y"}}},
			}, got)
		})

		t.Run("ステップの続き行を同じステップに含める", func(t *testing.T) {
			t.Parallel()

			got := workflow.SplitSteps(oneJob(t, "    steps:", "      - uses: x", "        with:", "          k: v"))

			require.Len(t, got, 1)
			assert.Len(t, got[0].Lines, 3)
		})

		t.Run("steps: と同じかそれより浅いキーでステップ列を終える", func(t *testing.T) {
			t.Parallel()

			got := workflow.SplitSteps(oneJob(t, "    steps:", "      - uses: x", "    timeout-minutes: 10"))

			assert.Equal(t, []workflow.Step{{Number: 4, Lines: []workflow.Line{{Number: 4, Text: "      - uses: x"}}}}, got)
		})

		t.Run("浅い桁のコメント行ではステップ列を終えない", func(t *testing.T) {
			t.Parallel()

			got := workflow.SplitSteps(oneJob(t, "    steps:", "      - uses: x", "    # 区切り", "      - run: y"))

			assert.Len(t, got, 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初のステップより前の行はどのステップにも入れない", func(t *testing.T) {
			t.Parallel()

			got := workflow.SplitSteps(oneJob(t, "    steps:", "      # 先頭の説明", "      - uses: x"))

			assert.Equal(t, []workflow.Step{{Number: 5, Lines: []workflow.Line{{Number: 5, Text: "      - uses: x"}}}}, got)
		})

		t.Run("steps: を持たないジョブは空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, workflow.SplitSteps(oneJob(t, "    uses: ./x.yaml")))
		})
	})
}
