package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// outcome は、run の結果と、コマンドとその子孫が書いた出力。
type outcome struct {
	code   int
	output string
}

// runToEnd は、run を呼び、その出力を終わりまで読みます。
// 書き込み側を受け継いだ子孫が 1 つでも残っていると、出力が終わらないので失敗します。
func runToEnd(ctx context.Context, t *testing.T, args ...string) outcome {
	t.Helper()

	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	code := run(ctx, args, writer, writer)

	require.NoError(t, writer.Close())
	require.NoError(t, reader.SetReadDeadline(time.Now().Add(10*time.Second)))

	output, err := io.ReadAll(reader)
	require.NoError(t, err, "子孫のプロセスが残っている")

	return outcome{code: code, output: string(output)}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数をそのまま渡し、出力を流して 0 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "1m", "sh", "-c", `printf '%s,' "$@"`, "sh", "a b", "-c")

			assert.Equal(t, outcome{code: 0, output: "a b,-c,"}, got)
		})

		t.Run("コマンドが子を残して終わったら、その子を止める", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "1m", "sh", "-c", `(trap '' TERM; sleep 60) & echo done`)

			assert.Equal(t, outcome{code: 0, output: "done\n"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドの終了コードをそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 3, runToEnd(t.Context(), t, "1m", "sh", "-c", "exit 3").code)
		})

		t.Run("上限を過ぎたら、SIGTERM を無視する孫まで止めて 124 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "1s", "sh", "-c", `sh -c "trap '' TERM; sleep 60; sleep 60" & wait`)

			assert.Equal(t, exitTimeout, got.code)
			assert.Contains(t, got.output, "FAIL: timed out after 1s: sh -c")
		})

		t.Run("中断されたら、上限を待たずにコマンドを止めて 1 を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer time.AfterFunc(500*time.Millisecond, cancel).Stop()

			assert.Equal(t, 1, runToEnd(ctx, t, "10m", "sh", "-c", "sleep 60").code)
		})

		t.Run("コマンドを起動できなければ、理由を出して 1 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "1m", "bounded-run-no-such-command")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.output, "executable file not found")
		})

		t.Run("コマンドが無ければ、使い方を出して 2 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "1m")

			assert.Equal(t, exitUsage, got.code)
			assert.Contains(t, got.output, "usage:")
		})

		t.Run("上限が時間の形でなければ、コマンドを走らせずに 2 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "10", "echo", "started")

			assert.Equal(t, exitUsage, got.code)
			assert.NotContains(t, got.output, "started")
		})

		t.Run("上限が 0 なら、コマンドを走らせずに 2 を返す", func(t *testing.T) {
			t.Parallel()

			got := runToEnd(t.Context(), t, "0s", "echo", "started")

			assert.Equal(t, exitUsage, got.code)
			assert.NotContains(t, got.output, "started")
		})
	})
}

func Test_exitStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーが無ければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 0, exitStatus(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シグナルで終わったコマンドなら 1 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 1, exitStatus(exec.CommandContext(t.Context(), "sh", "-c", "kill -KILL $$").Run()))
		})

		t.Run("終了コードを持たないエラーなら 1 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 1, exitStatus(xerrors.New("start failed")))
		})
	})
}
