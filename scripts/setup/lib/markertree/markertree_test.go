package markertree

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/setup/lib/markers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	marker = "sample-api"
	marked = "keep\nx // " + marker + ":line\n"
)

func newTree(t *testing.T, contents map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for rel, content := range contents {
		name := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
	}

	return root
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := fs.ReadFile(os.DirFS(root), rel)
	require.NoError(t, err)

	return string(content)
}

func all(string) bool { return true }

func TestStrip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印を落としたファイルと行数だけを返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"a.go": marked, "b.go": "keep\n", "sub/c.go": marked + "y // " + marker + ":line\n"})

			got, err := Strip(root, marker, all, false)

			require.NoError(t, err)
			assert.Equal(t, []File{{Path: "a.go", Removed: 1}, {Path: "sub/c.go", Removed: 2}}, got)
			assert.Equal(t, "keep\n", read(t, root, "a.go"))
			assert.Equal(t, "keep\n", read(t, root, "sub/c.go"))
		})

		t.Run("依存パッケージと git の置き場は、どの深さでも読まない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{".git/a": marked, "node_modules/a.js": marked, "vendor/a.go": marked, "sub/vendor/a.go": marked})

			got, err := Strip(root, marker, all, false)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Equal(t, marked, read(t, root, "sub/vendor/a.go"))
		})

		t.Run("include が偽を返すファイルと、ほかの印は残す", func(t *testing.T) {
			t.Parallel()

			other := "x // boilerplate-only" + ":line\n"
			root := newTree(t, map[string]string{"a.go": marked, "b.go": other})

			got, err := Strip(root, marker, func(rel string) bool { return rel != "a.go" }, false)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Equal(t, marked, read(t, root, "a.go"))
			assert.Equal(t, other, read(t, root, "b.go"))
		})

		t.Run("dry-run では、同じ一覧を返して書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"a.go": marked})

			got, err := Strip(root, marker, all, true)

			require.NoError(t, err)
			assert.Equal(t, []File{{Path: "a.go", Removed: 1}}, got)
			assert.Equal(t, marked, read(t, root, "a.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の誤りは、ファイルの名前を添えて返す", func(t *testing.T) {
			t.Parallel()

			_, err := Strip(newTree(t, map[string]string{"a.go": "// " + marker + ":begin\n"}), marker, all, false)

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
			require.ErrorContains(t, err, "a.go")
		})

		t.Run("木を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Strip(filepath.Join(t.TempDir(), "absent"), marker, all, true)

			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}
