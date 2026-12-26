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
)

var errWrite = xerrors.New("書けません")

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

func writeAction(t *testing.T, root, body string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(actionFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていれば成功を報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, action(goodKey))

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.NoError(t, err)
			assert.Equal(t, "✅ mise の版 / digest / キャッシュキーが揃っています\n", stdout.String())
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていなければ、違反をすべて報告する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, action("mise-old"))

			var stdout, stderr strings.Builder
			err := run(root, &stdout, &stderr)

			require.ErrorIs(t, err, lintreport.ErrViolation)
			assert.Empty(t, stdout.String())
			assert.Equal(t, "❌ .github/actions/setup-mise/action.yaml の版 / digest / キャッシュキーが揃っていません\n"+
				"   キャッシュキーが版を含んでいません（版 2026.7.12 / キー mise-old）\n"+
				"   キャッシュキーが digest の先頭 8 桁を含んでいません（dad54e0b / キー mise-old）\n", stderr.String())
		})

		t.Run("定義を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(t.TempDir(), io.Discard, io.Discard)

			require.ErrorIs(t, err, errUnreadable)
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("違反を報告できなければ、報告済みの違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, action("mise-old"))

			err := run(root, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("定義が壊れていれば、3 つの値が読めても失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, action(goodKey)+"broken: [\n")

			err := run(root, io.Discard, io.Discard)

			require.ErrorContains(t, err, actionFile+": parse: yaml: ")
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})

		t.Run("成功を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, action(goodKey))

			err := run(root, brokenWriter{}, io.Discard)

			require.ErrorIs(t, err, errWrite)
		})

		t.Run("mise を取得するステップが無ければ、違反と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeAction(t, root, "runs:\n  steps:\n    - run: x\n")

			err := run(root, io.Discard, io.Discard)

			require.ErrorIs(t, err, errNoInstall)
			require.ErrorContains(t, err, actionFile)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})
	})
}
