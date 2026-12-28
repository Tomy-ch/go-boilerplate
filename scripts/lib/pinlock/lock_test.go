package pinlock

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var entry = regexp.MustCompile(`^"([^"]+)"\s*=\s*"(v[0-9])"`)

func read(t *testing.T, body string) (map[string]string, error) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "pin.toml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return Read(path, entry, "make resolve")
}

func TestIsIgnorable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功と、ファイルが無いことは続行してよい", func(t *testing.T) {
			t.Parallel()

			_, err := Read(filepath.Join(t.TempDir(), "absent.toml"), entry, "make resolve")

			require.Error(t, err)
			assert.True(t, IsIgnorable(err))
			assert.True(t, IsIgnorable(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を読めないエラーでは続行しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, IsIgnorable(ErrInvalidLine))
			assert.False(t, IsIgnorable(os.ErrPermission))
		})
	})
}

func TestRead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行とコメント行を読み飛ばし、キーと値を読む", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "# 説明\n\n\"a\" = \"v1\"\n\"b\"=\"v2\"\n")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "v1", "b": "v2"}, lock)
		})

		t.Run("字下げした行とコメントを受け付ける", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "  # 説明\n\t\"a\" = \"v1\"\n")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "v1"}, lock)
		})

		t.Run("改行が CRLF でも読む", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "\"a\" = \"v1\"\r\n")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "v1"}, lock)
		})

		t.Run("最後の行に改行が無くても読む", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "\"a\" = \"v1\"")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "v1"}, lock)
		})

		t.Run("値の後ろの文字は、コメントでなくても無視する", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "\"a\" = \"v1\" # 説明\n\"b\" = \"v2\" 余分\n")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": "v1", "b": "v2"}, lock)
		})

		t.Run("空のファイルは、空の対応を返す", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "")

			require.NoError(t, err)
			assert.Empty(t, lock)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("代入として解釈できない行は、行番号、中身、直し方を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "\"a\" = \"v1\"\n壊れた行\n")

			require.ErrorIs(t, err, ErrInvalidLine)
			require.EqualError(t, err,
				`2 行目: "壊れた行"（make resolve を実行するか該当行を削除してください）: lockfile に解釈できない行があります`)
		})

		t.Run("読み飛ばした行も、行番号に数える", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "# 説明\n\n壊れた行\n")

			require.ErrorIs(t, err, ErrInvalidLine)
			require.ErrorContains(t, err, "3 行目")
		})

		t.Run("値が形式に合わなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "\"a\" = \"x1\"\n")

			require.ErrorIs(t, err, ErrInvalidLine)
			require.ErrorContains(t, err, "1 行目")
		})

		t.Run("空のキーは受け付けない", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "\"\" = \"v1\"\n")

			require.ErrorIs(t, err, ErrInvalidLine)
			require.ErrorContains(t, err, "1 行目")
		})

		t.Run("BOM の付いた 1 行目は受け付けない", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "\uFEFF\"a\" = \"v1\"\n")

			require.ErrorIs(t, err, ErrInvalidLine)
			require.ErrorContains(t, err, "1 行目")
		})

		t.Run("キーの重複は、後勝ちにせず、行番号、キー、直し方を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, "\"a\" = \"v1\"\n\"a\" = \"v2\"\n")

			require.ErrorIs(t, err, ErrDuplicateKey)
			require.EqualError(t, err,
				`2 行目: "a"（make resolve を実行するか重複行を削除してください）: lockfile にキーの重複があります`)
		})

		t.Run("ファイルが無ければ、無いと分かるエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := Read(filepath.Join(t.TempDir(), "absent.toml"), entry, "make resolve")

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("読み取れない長さの行が在れば、そこまでに読んだ対応を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			lock, err := read(t, "\"a\" = \"v1\"\n# "+strings.Repeat("x", bufio.MaxScanTokenSize)+"\n")

			require.ErrorIs(t, err, bufio.ErrTooLong)
			assert.Equal(t, map[string]string{"a": "v1"}, lock)
		})
	})
}
