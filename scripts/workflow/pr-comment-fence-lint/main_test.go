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

const fenceForBody = "          fence_for() {\n            local x=1\n          }\n"

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ、検査した workflow と実装の数を報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", fenceForBody)
			writeFile(t, root, ".github/workflows/b.yaml", fenceForBody)
			writeFile(t, root, ".github/workflows/c.yaml", "name: X\n")

			var stdout, stderr strings.Builder
			err := run(root, nil, &stdout, &stderr)

			require.NoError(t, err)
			assert.Equal(t, "✓ pr-comment-fence-lint: 3 ワークフロー / fence_for 実装 2 件すべて OK\n", stdout.String())
			assert.Empty(t, stderr.String())
		})

		t.Run("除外した workflow を、根拠付きで先に報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/w.yaml", strings.Join(append(passThrough(), interpolated), "\n"))

			var stdout strings.Builder
			err := run(root, []exclusion{{name: "w.yaml", reason: "#123"}}, &stdout, io.Discard)

			require.NoError(t, err)
			assert.Equal(t, "- span 検査を除外: w.yaml — #123\n"+
				"✓ pr-comment-fence-lint: 1 ワークフロー / fence_for 実装 0 件すべて OK\n", stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイル内の違反と実装の食い違いを、件数付きでまとめて報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", fenceForBody+"          echo '```'\n")
			writeFile(t, root, ".github/workflows/b.yaml", strings.Replace(fenceForBody, "x=1", "x=2", 1))

			var stdout, stderr strings.Builder
			err := run(root, nil, &stdout, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
			assert.Equal(t, "✗ .github/workflows/a.yaml:4: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: echo '```'\n"+
				"✗ .github/workflows/b.yaml: fence_for の実装が .github/workflows/a.yaml と一致しません。"+
				"フェンス長の計算は全複製で同一である必要があります\n\n"+
				"✗ pr-comment-fence-lint: 2 件の違反があります\n", stderr.String())
		})

		t.Run("workflow が無ければ、違反なしとせず失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(t.TempDir(), nil, io.Discard, io.Discard)

			require.ErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("違反を報告できなければ、報告済みの違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", "          echo '```'\n")

			err := run(root, nil, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("除外を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", "name: X\n")

			err := run(root, []exclusion{{name: "w.yaml", reason: "#123"}}, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})
	})
}
