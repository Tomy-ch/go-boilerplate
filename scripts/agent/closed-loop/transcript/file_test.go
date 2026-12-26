package transcript

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_readFirst(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初に存在するファイルを読む", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			write(t, filepath.Join(dir, "b"), "2番目")
			write(t, filepath.Join(dir, "c"), "3番目")

			got, err := readFirst([]string{filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "c")})

			require.NoError(t, err)
			assert.Equal(t, "2番目", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在するのに読めなければ、次を試さずに失敗する", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "a"), 0o700))
			write(t, filepath.Join(dir, "b"), "2番目")

			_, err := readFirst([]string{filepath.Join(dir, "a"), filepath.Join(dir, "b")})
			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("どれも無ければ、無いことを示して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readFirst([]string{filepath.Join(realDir(t), "a")})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_readRegular(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常のファイルをそのまま読む", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a.jsonl")
			write(t, file, "記録\n")

			got, err := readRegular(file)

			require.NoError(t, err)
			assert.Equal(t, "記録\n", got)
		})

		t.Run("圧縮された記録を展開して読む", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a.jsonl.zst")
			write(t, file, compressed(t, "記録\n"))

			got, err := readRegular(file)

			require.NoError(t, err)
			assert.Equal(t, "記録\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後がリンクなら開かない", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			write(t, filepath.Join(dir, "a"), "記録")
			require.NoError(t, os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "b")))

			_, err := readRegular(filepath.Join(dir, "b"))
			require.ErrorIs(t, err, syscall.ELOOP)
		})

		t.Run("途中のディレクトリがリンクなら読まない", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "real"), 0o700))
			write(t, filepath.Join(dir, "real", "a"), "記録")
			require.NoError(t, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "alias")))

			_, err := readRegular(filepath.Join(dir, "alias", "a"))
			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("FIFOを、書き手を待たずに拒む", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "fifo")
			require.NoError(t, syscall.Mkfifo(file, 0o600))

			_, err := readRegular(file)
			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("圧縮されていない中身の.zstは失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a.zst")
			write(t, file, "記録")

			_, err := readRegular(file)
			require.ErrorIs(t, err, zstd.ErrMagicMismatch)
		})
	})
}

func Test_verify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("いまその名前にある通常のファイルなら通す", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a")
			write(t, file, "記録")
			require.NoError(t, verify(opened(t, file), file))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いた後に同じ名前の別のファイルに替わっていれば失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a")
			write(t, file, "記録")

			f := opened(t, file)
			require.NoError(t, os.Rename(file, file+".old"))
			write(t, file, "別の記録")

			require.ErrorIs(t, verify(f, file), errNotRegular)
		})

		t.Run("開いた後に消えていれば失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a")
			write(t, file, "記録")

			f := opened(t, file)
			require.NoError(t, os.Remove(file))

			require.ErrorIs(t, verify(f, file), fs.ErrNotExist)
		})

		t.Run("閉じたファイルは確かめられずに失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a")
			write(t, file, "記録")

			f := opened(t, file)
			require.NoError(t, f.Close())

			require.ErrorIs(t, verify(f, file), os.ErrClosed)
		})
	})
}

func Test_expand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限ちょうどの大きさまで展開する", func(t *testing.T) {
			t.Parallel()

			got, err := expand(strings.NewReader(compressed(t, "12345")), 5)

			require.NoError(t, err)
			assert.Equal(t, "12345", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を超えれば、途中までの中身を返さずに失敗する", func(t *testing.T) {
			t.Parallel()

			got, err := expand(strings.NewReader(compressed(t, "123456")), 5)

			require.ErrorIs(t, err, errTooLarge)
			assert.Empty(t, got)
		})

		t.Run("末尾が欠けていれば、途中までの中身を返さずに失敗する", func(t *testing.T) {
			t.Parallel()

			whole := compressed(t, strings.Repeat("記録", 100))

			got, err := expand(strings.NewReader(whole[:len(whole)-4]), expandedLimit)

			require.Error(t, err)
			assert.Empty(t, got)
		})
	})
}

// realDir は、リンクを含まないパスの一時ディレクトリです。
func realDir(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return dir
}

func write(t *testing.T, file, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
}

func compressed(t *testing.T, content string) string {
	t.Helper()

	var out bytes.Buffer

	w, err := zstd.NewWriter(&out)
	require.NoError(t, err)

	_, err = w.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	return out.String()
}

func opened(t *testing.T, file string) *os.File {
	t.Helper()

	f, err := os.Open(file) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	return f
}
