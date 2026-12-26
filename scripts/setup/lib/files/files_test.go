package files

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

var errTransform = xerrors.New("transform failed")

func all(string) bool { return true }

func none(string) bool { return false }

func write(t *testing.T, root, rel, content string) string {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))

	return name
}

func read(t *testing.T, name string) string {
	t.Helper()

	content, err := os.ReadFile(name)
	require.NoError(t, err)

	return string(content)
}

func Test_List(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスを、ディレクトリごとの名前のバイト順で返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "b.txt", "")
			write(t, root, "Z.txt", "")
			write(t, root, "a/c.txt", "")
			write(t, root, "a.txt", "")

			got, err := List(root, none, all)
			require.NoError(t, err)
			assert.Equal(t, []string{"Z.txt", "a/c.txt", "a.txt", "b.txt"}, got)
		})

		t.Run("飛ばすディレクトリには降りない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "keep/a.txt", "")
			write(t, root, "keep/skip/b.txt", "")

			got, err := List(root, func(rel string) bool { return rel == "keep/skip" }, all)
			require.NoError(t, err)
			assert.Equal(t, []string{"keep/a.txt"}, got)
		})

		t.Run("条件に合うファイルだけを、相対パスで選ぶ", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "sub/a.go", "")
			write(t, root, "a.go", "")

			got, err := List(root, none, func(rel string) bool { return strings.HasPrefix(rel, "sub/") })
			require.NoError(t, err)
			assert.Equal(t, []string{"sub/a.go"}, got)
		})

		t.Run("シンボリックリンクは返さず、たどらない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			target := write(t, t.TempDir(), "dir/a.txt", "")
			write(t, root, "real.txt", "")
			require.NoError(t, os.Symlink(target, filepath.Join(root, "file-link.txt")))
			require.NoError(t, os.Symlink(filepath.Dir(target), filepath.Join(root, "dir-link")))

			got, err := List(root, none, all)
			require.NoError(t, err)
			assert.Equal(t, []string{"real.txt"}, got)
		})

		t.Run("ファイルが無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := List(t.TempDir(), none, all)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("root が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := List(filepath.Join(t.TempDir(), "absent"), none, all)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_Update(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変換した本文で書き換え、変わったと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, "sub/a.txt", "old")

			changed, err := Update(root, "sub/a.txt", func(content string) (string, error) { return content + "+new", nil }, false)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "old+new", read(t, name))
		})

		t.Run("ドライランでは書き込まず、同じ結果を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, "a.txt", "old")

			changed, err := Update(root, "a.txt", func(string) (string, error) { return "new", nil }, true)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "old", read(t, name))
		})

		t.Run("本文が同じなら、変わらないと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.txt", "same")

			changed, err := Update(root, "a.txt", func(content string) (string, error) { return content, nil }, false)
			require.NoError(t, err)
			assert.False(t, changed)
		})

		t.Run("ファイルが無ければ、変換を呼ばずに変わらないと返す", func(t *testing.T) {
			t.Parallel()

			called := false

			changed, err := Update(t.TempDir(), "absent.txt", func(string) (string, error) {
				called = true

				return "new", nil
			}, false)
			require.NoError(t, err)
			assert.False(t, changed)
			assert.False(t, called)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るのに読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "dir"), 0o750))

			changed, err := Update(root, "dir", func(string) (string, error) { return "new", nil }, false)
			require.ErrorContains(t, err, "dir を読めません")
			assert.False(t, changed)
		})

		t.Run("変換の誤りを返し、本文を変えない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, "a.txt", "old")

			changed, err := Update(root, "a.txt", func(string) (string, error) { return "new", errTransform }, false)
			require.ErrorIs(t, err, errTransform)
			assert.False(t, changed)
			assert.Equal(t, "old", read(t, name))
		})
	})
}

func Test_Overwrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権限を変えずに中身を入れ替える", func(t *testing.T) {
			t.Parallel()

			name := write(t, t.TempDir(), "run.sh", "old")
			require.NoError(t, os.Chmod(name, 0o700)) //nolint:gosec // 書き込みの既定と違う権限が残ることを見る

			require.NoError(t, Overwrite(name, "new"))

			info, err := os.Stat(name)
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm())
			assert.Equal(t, "new", read(t, name))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Overwrite(filepath.Join(t.TempDir(), "absent", "a.txt"), "new"), fs.ErrNotExist)
		})
	})
}
