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

var errWrite = xerrors.New("書けません")

// brokenWriter は、必ず失敗する書き込み先。
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

// writeFile は root 配下に親ディレクトリごとファイルを作る。
func writeFile(t *testing.T, root, name, body string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

const (
	scanRuleset = `[{"rules": [{"type": "required_status_checks",` +
		` "parameters": {"required_status_checks": [{"context": "scan"}]}}]}]`
	scanWorkflow = "on:\n  pull_request:\n\njobs:\n  scan:\n    steps: []\n"
)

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
			writeFile(t, root, ".github/workflows/other.yaml", "jobs:\n  other:\n")

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
			assert.Equal(t, "✘ required-check-lint: 1 件の不整合\n\n"+
				"  .github/settings/branch-protection.json\n"+
				"    :1  required context `scan` を報告する job は 1 件必要です（実際: 0）\n", stderr.String())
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

		t.Run("不整合を報告できなければ、報告済みの違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, scanRuleset)
			writeFile(t, root, ".github/workflows/other.yaml", "jobs:\n  other:\n")

			err := run(root, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})
	})
}

func Test_loadContexts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての ruleset から必須の検査だけを、重複を除いて集める", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, `[
				{"rules": [{"type": "deletion"}, {"type": "required_status_checks",
					"parameters": {"required_status_checks": [{"context": "a"}, {"context": "b"}]}}]},
				{"rules": [{"type": "required_status_checks",
					"parameters": {"required_status_checks": [{"context": "b"}, {"context": "c"}]}}]}
			]`)

			got, err := loadContexts(root)

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b", "c"}, got)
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

		t.Run("rules の無い ruleset を、必須の検査が無いものと見なさず失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, `[{"name": "x"}]`)

			_, err := loadContexts(root)

			require.ErrorIs(t, err, errNoRules)
		})

		t.Run("JSON として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, rulesetFile, "[")

			_, err := loadContexts(root)

			require.ErrorContains(t, err, "parse .github/settings/branch-protection.json")
		})

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadContexts(t.TempDir())

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}
