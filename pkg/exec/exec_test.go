package exec

import (
	"context"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const childLimit = 20 * time.Second

func requireDone(t *testing.T, done <-chan error, message string) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(childLimit):
		require.Fail(t, message)
		return nil
	}
}

// watchChild は、fifo の書き込み口を持つ子を見張ります。子は起動したら 1 行を書きます。
// 子だけが書き込み口を持ち、終わるまで閉じないなら、読み取りの終わりで子の終了が分かります。
func watchChild(t *testing.T, fifo string) (<-chan error, <-chan error) {
	t.Helper()
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	root, err := os.OpenRoot(filepath.Dir(fifo))
	require.NoError(t, err)

	ready, gone := make(chan error, 1), make(chan error, 1)
	go func() {
		alive, err := root.Open(filepath.Base(fifo))
		if err != nil {
			ready <- err
			return
		}
		defer func() { _ = alive.Close() }()
		_, err = io.ReadFull(alive, make([]byte, len("ready\n")))
		ready <- err
		_, err = io.Copy(io.Discard, alive)
		gone <- err
	}()
	t.Cleanup(func() {
		// 子が起動しなかったとき、書き込み口を待つ読み手を起こす。
		if w, err := root.OpenFile(filepath.Base(fifo), os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
		_ = root.Close()
	})

	return ready, gone
}

func TestOS_Output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドの標準出力を返す", func(t *testing.T) {
			t.Parallel()
			out, err := OS{}.Output(context.Background(), "", nil, "echo", []string{"hello"})
			require.NoError(t, err)
			assert.Equal(t, "hello\n", string(out))
		})

		t.Run("追加の環境変数がコマンドへ渡る", func(t *testing.T) {
			t.Parallel()
			out, err := OS{}.Output(context.Background(), "", []string{"FOO=bar"}, "sh", []string{"-c", `printf %s "$FOO"`})
			require.NoError(t, err)
			assert.Equal(t, "bar", string(out))
		})

		t.Run("取り消せない ctx なら、呼び出し元と同じプロセスグループで動く", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			done, finished := make(chan error, 1), make(chan struct{})
			go func() {
				defer close(finished)
				script := `echo $$ > pid.tmp && mv pid.tmp pid; n=0; while [ ! -e checked ] && [ $n -lt 300 ]; do sleep 0.1; n=$((n+1)); done`
				_, err := OS{}.Output(context.Background(), dir, nil, "sh", []string{"-c", script})
				done <- err
			}()
			t.Cleanup(func() {
				_ = os.WriteFile(filepath.Join(dir, "checked"), nil, 0o600)
				<-finished
			})

			var body []byte
			require.Eventually(t, func() bool {
				var err error
				body, err = fs.ReadFile(os.DirFS(dir), "pid")
				return err == nil
			}, childLimit, 10*time.Millisecond)
			pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
			require.NoError(t, err)
			group, err := syscall.Getpgid(pid)
			require.NoError(t, err)

			assert.Equal(t, syscall.Getpgrp(), group)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "checked"), nil, 0o600))
			require.NoError(t, requireDone(t, done, "コマンドが終わらない"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないコマンドはエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := OS{}.Output(context.Background(), "", nil, "definitely-not-a-real-command-xyz", nil)
			require.Error(t, err)
		})

		t.Run("非ゼロ終了コードはエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := OS{}.Output(context.Background(), "", nil, "false", nil)
			require.Error(t, err)
		})

		t.Run("ctx が終わると、標準出力を持つ子も止めて戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fifo := filepath.Join(t.TempDir(), "alive")
			ready, gone := watchChild(t, fifo)
			returned := make(chan error, 1)
			go func() {
				script := `{ echo ready >&3; exec sleep 60; } 3>"$1" & wait`
				_, err := OS{}.Output(ctx, "", nil, "sh", []string{"-c", script, "sh", fifo})
				returned <- err
			}()
			require.NoError(t, requireDone(t, ready, "子が起動しない"))

			cancel()

			require.NoError(t, requireDone(t, gone, "子が残っている"))
			require.Error(t, requireDone(t, returned, "ctx が終わっても戻らない"))
		})

		t.Run("コマンドが先に終わり、取り消しの後に子が標準出力を閉じても、子を止めてエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			fifo, closing := filepath.Join(dir, "alive"), filepath.Join(dir, "closing")
			ready, gone := watchChild(t, fifo)
			returned := make(chan error, 1)
			go func() {
				// 親が回収されるまで待ってから知らせる。
				script := `{ while kill -0 $$ 2>/dev/null; do sleep 0.1; done; echo ready >&3; while [ ! -e "$2" ]; do sleep 0.1; done; exec sleep 60 >/dev/null; } 3>"$1" &`
				_, err := OS{}.Output(ctx, "", nil, "sh", []string{"-c", script, "sh", fifo, closing})
				returned <- err
			}()
			require.NoError(t, requireDone(t, ready, "子が起動しない"))

			cancel()
			require.NoError(t, os.WriteFile(closing, nil, 0o600))

			require.Error(t, requireDone(t, returned, "標準出力が閉じても戻らない"))
			require.NoError(t, requireDone(t, gone, "子が残っている"))
		})

		t.Run("コマンドが先に終わり、子が標準出力を持ち続けると、子を止めてエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fifo := filepath.Join(t.TempDir(), "alive")
			ready, gone := watchChild(t, fifo)
			returned := make(chan error, 1)
			go func() {
				script := `{ echo ready >&3; exec sleep 60; } 3>"$1" &`
				_, err := OS{}.Output(ctx, "", nil, "sh", []string{"-c", script, "sh", fifo})
				returned <- err
			}()
			require.NoError(t, requireDone(t, ready, "子が起動しない"))

			require.ErrorIs(t, requireDone(t, returned, "標準出力が閉じるのを待ち続けている"), osexec.ErrWaitDelay)
			require.NoError(t, requireDone(t, gone, "子が残っている"))
		})
	})
}

func Test_killGroup(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わったプロセスなら、終わっていることを表すエラーを返す", func(t *testing.T) {
			t.Parallel()
			path, err := osexec.LookPath("true")
			require.NoError(t, err)
			cmd := &osexec.Cmd{Path: path, SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}
			require.NoError(t, cmd.Run())

			require.ErrorIs(t, killGroup(cmd.Process), os.ErrProcessDone)
		})
	})
}
