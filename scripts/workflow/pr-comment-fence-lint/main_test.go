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
	fenceForBody = "jobs:\n  a:\n    steps:\n      - run: |\n" +
		"          fence_for() {\n            local x=1\n          }\n"
	plain = "jobs:\n  a:\n    runs-on: x\n"
)

var errWrite = xerrors.New("書けません")

type brokenWriter struct{}

type failFirstWriter struct {
	failed  bool
	written strings.Builder
}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

func (w *failFirstWriter) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true

		return 0, errWrite
	}

	return w.written.Write(p)
}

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

		t.Run("違反が無ければ、検査した workflow と実装の数を報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", fenceForBody)
			writeFile(t, root, ".github/workflows/b.yaml", fenceForBody)
			writeFile(t, root, ".github/workflows/c.yaml", plain)

			var stdout, stderr strings.Builder
			err := run(root, nil, &stdout, &stderr)

			require.NoError(t, err)
			assert.Equal(t, "✓ pr-comment-fence-lint: 3 ワークフロー / fence_for 実装 2 件すべて OK\n", stdout.String())
			assert.Empty(t, stderr.String())
		})

		t.Run("除外した workflow を、根拠付きで先に報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/w.yaml", source([]string{interpolated}, usesLine))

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
			assert.Equal(t, "✗ .github/workflows/a.yaml:8: 固定長のフェンスが書かれています。本文がこのフェンスを閉じられるので、長さを fence_for で決めてください: echo '```'\n"+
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
			writeFile(t, root, ".github/workflows/a.yaml", source([]string{"          echo '```'"}))

			err := run(root, nil, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("除外を報告できなければ、成功を報告せずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", plain)

			var stdout failFirstWriter
			err := run(root, []exclusion{{name: "w.yaml", reason: "#123"}}, &stdout, io.Discard)

			require.ErrorIs(t, err, errWrite)
			assert.Empty(t, stdout.written.String())
		})

		t.Run("素通しの呼び出しがある workflow の span 補間だけでも、違反として報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", source([]string{interpolated}, usesLine))

			var stderr strings.Builder
			err := run(root, nil, io.Discard, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Contains(t, stderr.String(), "a.yaml:5: 本文素通しの呼び出し")
		})

		t.Run("中身の無い workflow があれば、検査済みに数えず失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", plain)
			writeFile(t, root, ".github/workflows/b.yaml", "")

			var stdout strings.Builder
			err := run(root, nil, &stdout, io.Discard)

			require.ErrorContains(t, err, ".github/workflows/b.yaml")
			require.NotErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
		})

		t.Run("宣言の書き方が違う fence_for も突き合わせる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", fenceForBody)
			writeFile(t, root, ".github/workflows/b.yaml", strings.NewReplacer("fence_for()", "fence_for ()", "x=1", "x=2").Replace(fenceForBody))

			var stderr strings.Builder
			err := run(root, nil, io.Discard, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Contains(t, stderr.String(), "b.yaml: fence_for の実装が .github/workflows/a.yaml と一致しません")
		})

		t.Run("読み取れない fence_for があれば、その workflow を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", source([]string{"          fence_for() { echo x; }"}))

			err := run(root, nil, io.Discard, io.Discard)

			require.ErrorIs(t, err, errFenceFor)
			require.ErrorContains(t, err, ".github/workflows/a.yaml")
		})

		t.Run("成功を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", plain)

			err := run(root, nil, brokenWriter{}, io.Discard)

			require.ErrorIs(t, err, errWrite)
		})

		t.Run("閉じていない fence_for を、別のステップの } で閉じたと見なさない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, ".github/workflows/a.yaml", "jobs:\n  a:\n    steps:\n"+
				"      - run: |\n          fence_for() {\n            x\n      - run: |\n          other() {\n          }\n")

			require.ErrorIs(t, run(root, nil, io.Discard, io.Discard), errFenceFor)
		})
	})
}
