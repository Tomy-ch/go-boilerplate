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
	cleanWorkflow   = "jobs:\n  a:\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n"
	leakingWorkflow = cleanWorkflow + "        token: ${{ secrets.NPM_TOKEN }}\n"
)

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ、検査した workflow とジョブの数を報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", cleanWorkflow)
			writeFile(t, root, ".github/workflows/b.yaml", "jobs:\n  b:\n")

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.NoError(t, err)
			assert.Equal(t, "✓ pr-comment-secret-lint: 2 ワークフロー / 1 ジョブすべて OK\n", stdout.String())
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反をファイルと行と件数付きで報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", leakingWorkflow)

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
			assert.Equal(t, "✘ pr-comment-secret-lint: 1 件の違反\n\n"+
				"  .github/workflows/a.yaml\n"+
				"    :5  ジョブ `a` は ./.github/actions/upsert-pr-comment を使うため `secrets.NPM_TOKEN` を渡せません"+
				"（マスキングは tee したファイルに効かず、生値が PR コメントに載ります）\n\n"+
				"検査 1 ワークフロー / 1 ジョブ中 1 件 NG\n", stderr.String())
		})

		t.Run("workflow が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(t.TempDir(), io.Discard, io.Discard)

			require.ErrorIs(t, err, workflow.ErrNoWorkflows)
		})

		t.Run("jobs: を読めない workflow があれば、その名前を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", cleanWorkflow)
			writeFile(t, root, ".github/workflows/b.yaml", "name: X\n")

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, workflow.ErrNoJobs)
			require.ErrorContains(t, err, ".github/workflows/b.yaml")
		})

		t.Run("コメントを投稿するジョブが 1 件も無ければ、問題なしとせず失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", "jobs:\n  a:\n")

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, errNoCommentingJobs)
		})

		t.Run("違反を報告できなければ、報告済みの違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", leakingWorkflow)

			err := run(root, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})
	})
}
