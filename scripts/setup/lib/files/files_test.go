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

		t.Run("読めないディレクトリがあれば、飛ばさずに失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			write(t, root, "locked/a", "")

			locked := filepath.Join(root, "locked")
			require.NoError(t, os.Chmod(locked, 0))
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // 後片付けのために戻す

			_, err := List(root, none, all)
			require.ErrorIs(t, err, fs.ErrPermission)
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

func Test_Remove(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るファイルとディレクトリを消し、宣言の順に返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "dir/a", "a")
			write(t, root, "b", "b")
			kept := write(t, root, "c", "c")

			removed, err := Remove(root, []string{"dir", "missing", "b"}, false)
			require.NoError(t, err)
			assert.Equal(t, []string{"dir", "b"}, removed)
			assert.NoDirExists(t, filepath.Join(root, "dir"))
			assert.NoFileExists(t, filepath.Join(root, "b"))
			assert.FileExists(t, kept)
		})

		t.Run("試しの実行では、同じ結果を返すが消さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, "a", "a")

			removed, err := Remove(root, []string{"a"}, true)
			require.NoError(t, err)
			assert.Equal(t, []string{"a"}, removed)
			assert.FileExists(t, name)
		})

		t.Run("シンボリックリンクは、指す先を消さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			target := write(t, root, "target/a", "a")
			require.NoError(t, os.Symlink("target", filepath.Join(root, "link")))

			removed, err := Remove(root, []string{"link"}, false)
			require.NoError(t, err)
			assert.Equal(t, []string{"link"}, removed)
			assert.FileExists(t, target)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートの外を指すものがあれば、ほかも消さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, "a", "a")

			_, err := Remove(root, []string{"a", "../outside"}, false)
			require.ErrorIs(t, err, ErrOutsideRoot)
			assert.FileExists(t, name)
		})

		t.Run("途中のリンクがルートの外を指すものがあれば、ほかも消さない", func(t *testing.T) {
			t.Parallel()

			root, outside := t.TempDir(), t.TempDir()
			kept := write(t, root, "a", "a")
			target := write(t, outside, "plan/a", "a")
			require.NoError(t, os.Symlink(outside, filepath.Join(root, "docs")))

			_, err := Remove(root, []string{"a", "docs/plan"}, false)
			require.ErrorIs(t, err, ErrOutsideRoot)
			assert.FileExists(t, kept)
			assert.FileExists(t, target)
		})

		t.Run("ルート自身を拒む", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()

			_, err := Remove(root, []string{"a/.."}, false)
			require.ErrorIs(t, err, ErrOutsideRoot)
			assert.DirExists(t, root)
		})

		t.Run("有無を確かめられないものがあれば、ほかも消さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "file", "")

			_, err := Remove(root, []string{"file", "file/child"}, false)
			require.ErrorContains(t, err, "file/child の有無を確かめられません")
			assert.FileExists(t, filepath.Join(root, "file"))
		})

		t.Run("消せなければ失敗し、消せた分を返す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			write(t, root, "a", "")
			write(t, root, "locked/b", "")

			locked := filepath.Join(root, "locked")
			require.NoError(t, os.Chmod(locked, 0o500))       //nolint:gosec // 消せない状態を作る
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // 後片付けのために戻す

			removed, err := Remove(root, []string{"a", "locked/b"}, false)
			require.ErrorIs(t, err, fs.ErrPermission)
			assert.Equal(t, []string{"a"}, removed)
		})
	})
}

func Test_EnsureWritable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を変えない", func(t *testing.T) {
			t.Parallel()

			name := write(t, t.TempDir(), "a", "本文")

			require.NoError(t, EnsureWritable(name))

			content, err := os.ReadFile(name)
			require.NoError(t, err)
			assert.Equal(t, "本文", string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いファイルを、作らずに拒む", func(t *testing.T) {
			t.Parallel()

			name := filepath.Join(t.TempDir(), "absent")

			require.ErrorIs(t, EnsureWritable(name), fs.ErrNotExist)
			assert.NoFileExists(t, name)
		})
	})
}

func Test_isInside(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートの中のものと、親がまだ無いものは中とみなす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a/b", "")

			for _, rel := range []string{"a/b", "absent/b"} {
				got, err := isInside(root, rel)
				require.NoError(t, err)
				assert.True(t, got, rel)
			}
		})

		t.Run("ルートの中を指す親のリンクは中とみなす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a/b", "")
			require.NoError(t, os.Symlink("a", filepath.Join(root, "link")))

			got, err := isInside(root, "link/b")
			require.NoError(t, err)
			assert.True(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := isInside(filepath.Join(t.TempDir(), "absent"), "a")
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_localPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクを辿らずに .. と末尾の区切りを畳む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "sub", localPath("sub/link/.."))
			assert.Equal(t, filepath.Join("a", "b"), localPath("a/b/"))
		})
	})
}
