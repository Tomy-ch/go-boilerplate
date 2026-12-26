package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

func file(name string, lines ...string) workflow.File {
	return workflow.File{Path: workflow.Dir + "/" + name, Source: strings.Join(lines, "\n")}
}

// scanFile は、job scan を絞り込みの無い pull_request で起動する workflow を返す。
func scanFile(name string) workflow.File {
	return file(name, "on:", "  pull_request:", "", "jobs:", "  scan:", "    steps: []")
}

func findingsOf(t *testing.T, contexts []string, files []workflow.File) []lintreport.Finding {
	t.Helper()

	findings, err := checkRequiredChecks(contexts, files)
	require.NoError(t, err)

	return findings
}

func Test_checkRequiredChecks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フィルタの無い pull_request で報告する job が 1 件なら通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findingsOf(t, []string{"scan"}, []workflow.File{scanFile("scan.yaml")}))
		})

		t.Run("push 側のフィルタは残っていてよい", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findingsOf(t, []string{"scan"}, []workflow.File{
				file("scan.yaml", "on:", "  push:", "    paths:", "      - '**/*.go'", "  pull_request:", "", "jobs:", "  scan:", "    steps: []"),
			}))
		})

		t.Run("required でない job は起動条件を問わない", func(t *testing.T) {
			t.Parallel()

			other := file("other.yaml", "on:", "  pull_request:", "    paths:", "      - 'x'", "", "jobs:", "  other:", "    steps: []")

			assert.Empty(t, findingsOf(t, []string{"scan"}, []workflow.File{scanFile("scan.yaml"), other}))
		})

		t.Run("pull_request の後続イベントに付いたフィルタは拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findingsOf(t, []string{"scan"}, []workflow.File{
				file("scan.yaml", "on:", "  pull_request:", "  push:", "    paths:", "      - '**/*.go'", "", "jobs:", "  scan:", "    steps: []"),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("jobs 宣言のないワークフローを失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := checkRequiredChecks([]string{"scan"}, []workflow.File{scanFile("scan.yaml"), file("invalid.yaml", "name: invalid")})

			require.ErrorIs(t, err, workflow.ErrNoJobs)
			require.ErrorContains(t, err, ".github/workflows/invalid.yaml")
		})

		t.Run("報告する job が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t, []string{"scan"}, nil)

			require.Len(t, got, 1)
			assert.Equal(t, rulesetFile, got[0].File)
			assert.Contains(t, got[0].Message, "job は 1 件必要です（実際: 0）")
		})

		t.Run("報告する job が複数あれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t, []string{"scan"}, []workflow.File{scanFile("scan.yaml"), scanFile("scan-copy.yaml")})

			require.Len(t, got, 1)
			assert.Contains(t, got[0].Message, "（実際: 2）")
		})

		t.Run("pull_request に paths が残っていれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t,
				[]string{"scan"},
				[]workflow.File{
					file("scan.yaml", "on:", "  pull_request:", "    paths:", "      - '**/*.go'", "", "jobs:", "  scan:", "    steps: []"),
				},
			)

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 3, got[0].Line)
			assert.Contains(t, got[0].Message, "`paths` が残っています")
		})

		t.Run("pull_request に branches が残っていれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t,
				[]string{"scan"},
				[]workflow.File{
					file("scan.yaml", "on:", "  pull_request:", "    branches:", "      - develop", "", "jobs:", "  scan:", "    steps: []"),
				},
			)

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 3, got[0].Line)
			assert.Contains(t, got[0].Message, "`branches` が残っています")
		})

		t.Run("on: が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t, []string{"scan"}, []workflow.File{file("scan.yaml", "jobs:", "  scan:", "    steps: []")})

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 1, got[0].Line)
			assert.Contains(t, got[0].Message, "pull_request トリガーがありません")
		})

		t.Run("pull_request トリガーが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := findingsOf(t,
				[]string{"scan"},
				[]workflow.File{file("scan.yaml", "on:", "  push:", "", "jobs:", "  scan:", "    steps: []")},
			)

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 1, got[0].Line)
			assert.Contains(t, got[0].Message, "pull_request トリガーがありません")
		})
	})
}

func Test_checkTrigger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("絞り込みが無ければ違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkTrigger("scan", scanFile("scan.yaml")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残った絞り込みを 1 つずつ、その行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkTrigger("scan", file("scan.yaml", "on:", "  pull_request:", "    paths:", "      - 'x'", "    branches:", "      - 'y'"))

			require.Len(t, got, 2)
			assert.Equal(t, 3, got[0].Line)
			assert.Equal(t, 5, got[1].Line)
		})

		t.Run("トリガーが無ければ 1 件だけ挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, checkTrigger("scan", file("scan.yaml", "on:", "  push:")), 1)
		})
	})
}

func Test_pullRequestFilters(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("4 種類の絞り込みを、行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(strings.Join([]string{
				"name: X", "on: # 起動", "  pull_request: # PR",
				"    paths:", "      - 'x'", "    paths-ignore:", "      - 'x'",
				"    branches:", "      - 'x'", "    branches-ignore:", "      - 'x'",
			}, "\n"))

			require.True(t, ok)
			assert.Equal(t, []filter{
				{key: "paths", line: 4},
				{key: "paths-ignore", line: 6},
				{key: "branches", line: 8},
				{key: "branches-ignore", line: 10},
			}, got)
		})

		t.Run("次のトップレベルキーから先は見ない", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters("on:\n  pull_request:\njobs:\n    paths:")

			require.True(t, ok)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("on: が無ければ、トリガーが無いことを返す", func(t *testing.T) {
			t.Parallel()

			_, ok := pullRequestFilters("  pull_request:")

			assert.False(t, ok)
		})

		t.Run("on: より前の pull_request: をトリガーと見なさない", func(t *testing.T) {
			t.Parallel()

			_, ok := pullRequestFilters("x:\n  pull_request:\non:\n  push:")

			assert.False(t, ok)
		})
	})
}
