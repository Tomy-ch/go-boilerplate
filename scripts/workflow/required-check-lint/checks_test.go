package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

func file(t *testing.T, name string, lines ...string) workflow.File {
	t.Helper()

	parsed, err := workflow.Parse(workflow.Dir+"/"+name, strings.Join(lines, "\n"))
	require.NoError(t, err)

	return parsed
}

func scanFile(t *testing.T, name string) workflow.File {
	t.Helper()

	return file(t, name, "on:", "  pull_request:", "", "jobs:", "  scan:", "    steps: []")
}

// triggers は、lines の起動条件を持つ workflow を返す。
func triggers(t *testing.T, lines ...string) workflow.File {
	t.Helper()

	return file(t, "scan.yaml", append(lines, "jobs:", "  scan:", "    steps: []")...)
}

func Test_checkRequiredChecks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フィルタの無い pull_request で報告する job が 1 件なら通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRequiredChecks([]string{"scan"}, []workflow.File{scanFile(t, "scan.yaml")}))
		})

		t.Run("push 側のフィルタは残っていてよい", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRequiredChecks([]string{"scan"}, []workflow.File{
				file(t, "scan.yaml", "on:", "  push:", "    paths:", "      - '**/*.go'", "  pull_request:", "", "jobs:", "  scan:", "    steps: []"),
			}))
		})

		t.Run("required でない job は起動条件を問わない", func(t *testing.T) {
			t.Parallel()

			other := file(t, "other.yaml", "on:", "  pull_request:", "    paths:", "      - 'x'", "", "jobs:", "  other:", "    steps: []")

			assert.Empty(t, checkRequiredChecks([]string{"scan"}, []workflow.File{scanFile(t, "scan.yaml"), other}))
		})

		t.Run("pull_request の後続イベントに付いたフィルタは拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRequiredChecks([]string{"scan"}, []workflow.File{
				file(t, "scan.yaml", "on:", "  pull_request:", "  push:", "    paths:", "      - '**/*.go'", "", "jobs:", "  scan:", "    steps: []"),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("報告する job が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks([]string{"scan"}, nil)

			require.Len(t, got, 1)
			assert.Equal(t, rulesetFile, got[0].File)
			assert.Contains(t, got[0].Message, "job は 1 件必要です（実際: 0）")
		})

		t.Run("報告する job が複数あれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks([]string{"scan"}, []workflow.File{scanFile(t, "scan.yaml"), scanFile(t, "scan-copy.yaml")})

			require.Len(t, got, 1)
			assert.Contains(t, got[0].Message, "（実際: 2）")
		})

		t.Run("pull_request に paths が残っていれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks(
				[]string{"scan"},
				[]workflow.File{
					file(t, "scan.yaml", "on:", "  pull_request:", "    paths:", "      - '**/*.go'", "", "jobs:", "  scan:", "    steps: []"),
				},
			)

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 3, got[0].Line)
			assert.Contains(t, got[0].Message, "`paths` が残っています")
		})

		t.Run("pull_request に branches が残っていれば失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks(
				[]string{"scan"},
				[]workflow.File{
					file(t, "scan.yaml", "on:", "  pull_request:", "    branches:", "      - develop", "", "jobs:", "  scan:", "    steps: []"),
				},
			)

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 3, got[0].Line)
			assert.Contains(t, got[0].Message, "`branches` が残っています")
		})

		t.Run("on: が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks([]string{"scan"}, []workflow.File{file(t, "scan.yaml", "jobs:", "  scan:", "    steps: []")})

			require.Len(t, got, 1)
			assert.Equal(t, ".github/workflows/scan.yaml", got[0].File)
			assert.Equal(t, 1, got[0].Line)
			assert.Contains(t, got[0].Message, "pull_request トリガーがありません")
		})

		t.Run("pull_request トリガーが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			got := checkRequiredChecks(
				[]string{"scan"},
				[]workflow.File{file(t, "scan.yaml", "on:", "  push:", "", "jobs:", "  scan:", "    steps: []")},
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

			assert.Empty(t, checkTrigger("scan", scanFile(t, "scan.yaml")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残った絞り込みを 1 つずつ、その行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := checkTrigger("scan", triggers(t, "on:", "  pull_request:", "    paths:", "      - 'x'", "    branches:", "      - 'y'"))

			require.Len(t, got, 2)
			assert.Equal(t, 3, got[0].Line)
			assert.Contains(t, got[0].Message, "`paths` が残っています")
			assert.Equal(t, 5, got[1].Line)
			assert.Contains(t, got[1].Message, "`branches` が残っています")
		})

		t.Run("トリガーが無ければ、そのことを 1 件だけ挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []lintreport.Finding{{
				File:    ".github/workflows/scan.yaml",
				Line:    1,
				Message: "required context `scan` の workflow に pull_request トリガーがありません",
			}}, checkTrigger("scan", triggers(t, "on:", "  push:")))
		})
	})
}

func Test_pullRequestFilters(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("4 種類の絞り込みを、行番号付きで返す", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t,
				"name: X", "on: # 起動", "  pull_request: # PR",
				"    paths:", "      - 'x'", "    paths-ignore:", "      - 'x'",
				"    branches:", "      - 'x'", "    branches-ignore:", "      - 'x'",
			))

			require.True(t, ok)
			assert.Equal(t, []filter{
				{key: "paths", line: 4},
				{key: "paths-ignore", line: 6},
				{key: "branches", line: 8},
				{key: "branches-ignore", line: 10},
			}, got)
		})

		t.Run("1 行で書いた絞り込みも返す", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on:", "  pull_request:", "    branches: [develop]"))

			require.True(t, ok)
			assert.Equal(t, []filter{{key: "branches", line: 3}}, got)
		})

		t.Run("波括弧で書いた絞り込みも返す", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on: {pull_request: {paths: ['x']}}"))

			require.True(t, ok)
			assert.Equal(t, []filter{{key: "paths", line: 1}}, got)
		})

		t.Run("桁 0 のコメントの後ろにある絞り込みも返す", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on:", "  pull_request:", "# 対象", "    branches:", "      - develop"))

			require.True(t, ok)
			assert.Equal(t, []filter{{key: "branches", line: 4}}, got)
		})

		t.Run("絞り込みではないキーは返さない", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on:", "  pull_request:", "    types: [opened]"))

			require.True(t, ok)
			assert.Empty(t, got)
		})

		t.Run("列で書いたトリガーを見つける", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on: [push, pull_request]"))

			require.True(t, ok)
			assert.Empty(t, got)
		})

		t.Run("名前だけで書いたトリガーを見つける", func(t *testing.T) {
			t.Parallel()

			got, ok := pullRequestFilters(triggers(t, "on: pull_request"))

			require.True(t, ok)
			assert.Empty(t, got)
		})

		t.Run("on: が無ければ、トリガーが無いことを返す", func(t *testing.T) {
			t.Parallel()

			_, ok := pullRequestFilters(triggers(t, "name: X"))

			assert.False(t, ok)
		})

		t.Run("pull_request という名前のジョブをトリガーと見なさない", func(t *testing.T) {
			t.Parallel()

			_, ok := pullRequestFilters(file(t, "scan.yaml", "on:", "  push:", "jobs:", "  pull_request:", "    steps: []"))

			assert.False(t, ok)
		})

		t.Run("pull_request_target をトリガーと見なさない", func(t *testing.T) {
			t.Parallel()

			_, ok := pullRequestFilters(triggers(t, "on:", "  pull_request_target:"))

			assert.False(t, ok)
		})
	})
}
