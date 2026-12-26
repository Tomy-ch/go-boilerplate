package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const (
	scanRuleset = `[{"rules": [{"type": "required_status_checks",` +
		` "parameters": {"required_status_checks": [{"context": "scan"}]}}]}]`
	scanWorkflow = "on:\n  pull_request:\n    types: [opened, synchronize, reopened, edited]\n\njobs:\n  scan:\n    steps: []\n"
)

var errWrite = xerrors.New("書けません")

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

func writeFile(t *testing.T, root, name, body string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていれば、必須の検査の数を報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/scan.yaml", scanWorkflow)

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.NoError(t, err)
			assert.Equal(t, "✓ required-check-lint: 1 required contexts の報告 job と起動条件すべて OK\n", stdout.String())
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不整合を件数付きで報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/other.yaml", "jobs:\n  other:\n    runs-on: x\n")

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
			assert.Equal(t, "✘ required-check-lint: 1 件の不整合\n\n"+
				"  .github/settings/branch-protection.json\n"+
				"    :1  required context `scan` を報告する job は 1 件必要です"+
				"（実際: 0。name: のある job は、id でなくその名前で報告します）\n", stderr.String())
		})

		t.Run("ruleset を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/scan.yaml", scanWorkflow)

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("workflow が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("job を読み取れない workflow があれば、違反とは区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/scan.yaml", scanWorkflow)
			writeFile(t, root, ".github/workflows/invalid.yaml", "name: invalid\n")

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, workflow.ErrNoJobs)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("不整合を報告できなければ、報告済みの違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/other.yaml", "jobs:\n  other:\n    runs-on: x\n")

			err := run(root, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("成功を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/scan.yaml", scanWorkflow)

			err := run(root, brokenWriter{}, io.Discard)

			require.ErrorIs(t, err, errWrite)
		})
	})
}

func Test_loadContexts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ruleset が必須とする検査の名前を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)

			got, err := loadContexts(root)

			require.NoError(t, err)
			assert.Equal(t, []string{"scan"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須の検査が 1 件も無ければ、問題なしとせず失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, `[{"rules": [{"type": "deletion"}]}]`)

			_, err := loadContexts(root)

			require.ErrorIs(t, err, errNoChecks)
		})

		t.Run("ruleset の形が違えば、ファイルの名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, `[{"name": "x"}]`)

			_, err := loadContexts(root)

			require.ErrorIs(t, err, errRulesetShape)
			require.ErrorContains(t, err, rulesetFile)
		})

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadContexts(t.TempDir())

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}
