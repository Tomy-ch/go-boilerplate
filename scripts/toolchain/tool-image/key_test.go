package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const override = "services:\n  go_runner:\n    image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}\n" +
	"  node_runner:\n    image: localhost/gobp-tools/node_tools:${TOOL_IMAGE_TAG:?make から}\n" +
	"  other:\n    image: golang:1\n"

// newTree は、イメージの入力がそろった作業ツリーを作ります。
func newTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, dockerfilePath, "FROM a AS go_tools\nCOPY mise.toml ./\n")
	write(t, root, composePath, "services: {}\n")
	write(t, root, overridePath, override)
	write(t, root, ignorePath, "docs/\n")
	write(t, root, "mise.toml", "go = 1\n")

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

		t.Run("どの入力の中身が変わっても、別のタグになる", func(t *testing.T) {
			t.Parallel()

			seen := map[string]string{key(t, newTree(t), ""): "変更なし"}

			for _, name := range []string{composePath, overridePath, ignorePath, "mise.toml", dockerfilePath} {
				root := newTree(t)
				before, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // テスト内で組み立てたパス
				require.NoError(t, err)
				write(t, root, name, string(before)+"# x\n")

				got := key(t, root, "")
				assert.NotContains(t, seen, got, name)
				seen[got] = name
			}
		})

		t.Run("実行できるかが変われば、別のタグになる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := key(t, root, "")
			require.NoError(t, os.Chmod(filepath.Join(root, "mise.toml"), 0o700)) //nolint:gosec // 実行ビットを試す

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
			assert.ErrorContains(t, err, "absent.txt")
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

		t.Run("中身と、実行できるかを返す", func(t *testing.T) {
			t.Parallel()

			content, executable, err := readInput(newTree(t), "mise.toml")

			require.NoError(t, err)
			assert.Equal(t, "go = 1\n", string(content))
			assert.False(t, executable)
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

		t.Run("読めないファイルは失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := newTree(t)
			require.NoError(t, os.Chmod(filepath.Join(root, "mise.toml"), 0))

			_, _, err := readInput(root, "mise.toml")

			require.ErrorIs(t, err, os.ErrPermission)
		})
	})
}

func Test_writeField(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前と中身の境が違えば、別の並びになる", func(t *testing.T) {
			t.Parallel()

			var first, second strings.Builder
			writeField(&first, "a", []byte("b 1 c"))
			writeField(&second, "a 5 b", []byte("c"))

			assert.NotEqual(t, first.String(), second.String())
		})
	})
}
