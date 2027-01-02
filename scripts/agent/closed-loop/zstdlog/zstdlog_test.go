package zstdlog

import (
	"bytes"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingOnce は、最初の読み取りだけ失敗します。
type failingOnce struct {
	io.Reader

	failed bool
}

func (r *failingOnce) Read(p []byte) (int, error) {
	if !r.failed {
		r.failed = true

		return 0, fs.ErrPermission
	}

	return r.Reader.Read(p)
}

func TestExpand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("圧縮された記録を展開する", func(t *testing.T) {
			t.Parallel()

			got, err := Expand(strings.NewReader(compressed(t, "記録\n")))

			require.NoError(t, err)
			assert.Equal(t, "記録\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("圧縮されていない中身は失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Expand(strings.NewReader("記録"))
			require.ErrorIs(t, err, zstd.ErrMagicMismatch)
		})

		t.Run("1バイトも無い入力は、空の中身とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Expand(strings.NewReader(""))
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})

		t.Run("最初の読み取りに失敗すれば、続きを読まずにその失敗を返す", func(t *testing.T) {
			t.Parallel()

			_, err := Expand(&failingOnce{Reader: strings.NewReader(compressed(t, "記録"))})
			require.ErrorIs(t, err, fs.ErrPermission)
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

			whole := compressed(t, "記録")

			got, err := expand(strings.NewReader(whole+whole[:len(whole)-4]), expandedLimit)

			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.Empty(t, got)
		})
	})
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
