package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const override = "services:\n  go_runner:\n    image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}\n" +
	"  node_runner:\n    image: localhost/gobp-tools/node_tools:${TOOL_IMAGE_TAG:?make から}\n" +
	"  other:\n    image: golang:${TOOL_IMAGE_TAG:?make から}\n" +
	"  joined:\n    image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}${EXTRA:-x}\n"

func newTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, dockerfilePath, "FROM a AS go_tools\nCOPY mise.toml mise.tool.toml ./\n")
	write(t, root, composePath, "services: {}\n")
	write(t, root, overridePath, override)
	write(t, root, ignorePath, "docs/\n")
	write(t, root, "mise.toml", "go = 1\n")
	write(t, root, "mise.tool.toml", "sqlc = 1\n")

	return root
}

func write(t *testing.T, root, name, content string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func key(t *testing.T, root, platform string) string {
	t.Helper()

	got, err := imageKey(root, platform)
	require.NoError(t, err)

	return got
}

func requireOtherKey(t *testing.T, name string) {
	t.Helper()

	root := newTree(t)
	before := key(t, root, "")
	content, err := fs.ReadFile(os.DirFS(root), name)
	require.NoError(t, err)
	write(t, root, name, string(content)+"# x\n")

	assert.NotEqual(t, before, key(t, root, ""))
}

func chmod(t *testing.T, root, name string, mode fs.FileMode) {
	t.Helper()

	dir, err := os.OpenRoot(root)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dir.Close()) })
	require.NoError(t, dir.Chmod(name, mode))
}

func Test_imageKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の場所でも、入力が同じなら同じタグになる", func(t *testing.T) {
			t.Parallel()

			first, second := newTree(t), newTree(t)
			write(t, second, "unrelated.txt", "x")

			assert.Equal(t, key(t, first, ""), key(t, second, ""))
		})

		t.Run("Dockerfile が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, dockerfilePath)
		})

		t.Run("docker-compose.yaml が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, composePath)
		})

		t.Run("override が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, overridePath)
		})

		t.Run(".dockerignore が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, ignorePath)
		})

		t.Run("最初の COPY の元 が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, "mise.toml")
		})

		t.Run("2 つ目の COPY の元 が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			requireOtherKey(t, "mise.tool.toml")
		})

		t.Run("2 つの入力の中身が入れ替われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := key(t, root, "")
			write(t, root, "mise.toml", "sqlc = 1\n")
			write(t, root, "mise.tool.toml", "go = 1\n")

			assert.NotEqual(t, before, key(t, root, ""))
		})

		t.Run("COPY が写す権限が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := key(t, root, "")
			chmod(t, root, "mise.toml", 0o640)

			assert.NotEqual(t, before, key(t, root, ""))
		})

		t.Run("platform が変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			assert.NotEqual(t, key(t, root, ""), key(t, root, "linux/amd64"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Dockerfile が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := imageKey(t.TempDir(), "")

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("COPY の元が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, dockerfilePath, "FROM a\nCOPY absent.txt ./\n")

			_, err := imageKey(root, "")

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "absent.txt")
		})

		t.Run("Dockerfile 専用の ignore が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ownIgnorePath, "mise.toml\n")

			_, err := imageKey(root, "")

			require.ErrorIs(t, err, errOwnIgnore)
		})

		t.Run("Dockerfile を読み取れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, dockerfilePath, "FROM a\nADD mise.toml ./\n")

			_, err := imageKey(root, "")

			require.ErrorIs(t, err, errUnsupported)
		})
	})
}

func Test_readInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身と権限を返す", func(t *testing.T) {
			t.Parallel()

			content, mode, err := readInput(newTree(t), "mise.toml")

			require.NoError(t, err)
			assert.Equal(t, "go = 1\n", string(content))
			assert.Equal(t, fs.FileMode(0o600), mode)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリは失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := readInput(newTree(t), "docker")

			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("リンクは、リンク先を読まずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Symlink("mise.toml", filepath.Join(root, "link")))

			_, _, err := readInput(root, "link")

			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("途中のディレクトリがリンクなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "real/a.txt", "a\n")
			require.NoError(t, os.Symlink("real", filepath.Join(root, "link")))

			_, _, err := readInput(root, "link/a.txt")

			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("読めないファイルは失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := newTree(t)
			chmod(t, root, "mise.toml", 0)

			_, _, err := readInput(root, "mise.toml")

			require.ErrorIs(t, err, os.ErrPermission)
		})
	})
}

func Test_writeField(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の境が違えば、別の並びになる", func(t *testing.T) {
			t.Parallel()

			var first, second strings.Builder
			writeField(&first, "n", []byte("a"))
			writeField(&first, "n", []byte("b"))
			writeField(&second, "n", []byte("an b"))

			assert.NotEqual(t, first.String(), second.String())
		})

		t.Run("次の値の始まりに見える値でも、別の並びになる", func(t *testing.T) {
			t.Parallel()

			var first, second strings.Builder
			writeField(&first, "n", []byte("a"))
			writeField(&first, "n", []byte("b"))
			writeField(&second, "n", []byte("a1 n b"))

			assert.NotEqual(t, first.String(), second.String())
		})
	})
}
