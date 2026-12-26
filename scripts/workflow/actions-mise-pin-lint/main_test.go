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

// brokenWriter は、必ず失敗する書き込み先。
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

// writeAction は root 配下に setup-mise の定義を作る。
func writeAction(t *testing.T, root, cacheKey string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(actionFile))
	body := "key: " + cacheKey + "\nMISE_VERSION: " + version + "\nMISE_SHA256: " + digest + "\n"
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
			writeAction(t, root, goodKey)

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
			writeAction(t, root, "mise-old")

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
			writeAction(t, root, "mise-old")

			err := run(root, brokenWriter{}, brokenWriter{})

			require.ErrorIs(t, err, errWrite)
			require.NotErrorIs(t, err, lintreport.ErrViolation)
		})
	})
}
