package main

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_feed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準入力を渡し、標準出力をそのまま返す", func(t *testing.T) {
			t.Parallel()

			input := strings.Repeat("材料\n", 100_000)

			got, err := feed(t.Context(), t.TempDir(), input, "cat")

			require.NoError(t, err)
			assert.Equal(t, input, got)
		})

		t.Run("渡された場所で、引数を変えずに実行する", func(t *testing.T) {
			t.Parallel()

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			got, err := feed(t.Context(), dir, "", "sh", "-c", `pwd -P; printf '%s' "$1"`, "sh", "a b")

			require.NoError(t, err)
			assert.Equal(t, dir+"\na b", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したら、標準エラーの中身を含めずに、名前と終了の理由を示す", func(t *testing.T) {
			t.Parallel()

			_, err := feed(t.Context(), t.TempDir(), "", "sh", "-c", "echo 記録の中身 >&2; exit 3")

			require.ErrorContains(t, err, "sh に失敗しました")
			require.ErrorContains(t, err, "exit status 3")
			assert.NotContains(t, err.Error(), "記録の中身")
		})

		t.Run("始まる前に中断されていれば、実行しない", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			dir := t.TempDir()
			_, err := feed(ctx, dir, "", "touch", "ran")

			require.ErrorIs(t, err, context.Canceled)
			assert.NoFileExists(t, filepath.Join(dir, "ran"))
		})

		t.Run("時間切れなら、時間切れと分かるように返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()

			_, err := feed(ctx, t.TempDir(), "", "sleep", "60")

			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("中断したら、孫プロセスも残さない", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			pipe := filepath.Join(dir, "alive")
			require.NoError(t, syscall.Mkfifo(pipe, 0o600))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			failed := make(chan error, 1)

			go func() {
				_, err := feed(ctx, dir, "", "sh", "-c", "exec 3>alive; sleep 60 >/dev/null 2>&1 & echo ready >&3; wait")
				failed <- err
			}()

			reader, err := os.Open(pipe)
			require.NoError(t, err)

			defer reader.Close()

			buffered := bufio.NewReader(reader)
			ready, err := buffered.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "ready\n", ready)

			cancel()
			require.ErrorIs(t, <-failed, context.Canceled)

			// 書き手がすべて終わるまで、名前付きパイプの読み取りは終わらない。
			ended := make(chan error, 1)

			go func() {
				_, err := io.Copy(io.Discard, buffered)
				ended <- err
			}()

			select {
			case err := <-ended:
				require.NoError(t, err)
			case <-time.After(20 * time.Second):
				require.Fail(t, "孫プロセスが残っている")
			}
		})
	})
}
