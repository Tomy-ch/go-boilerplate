package main

import (
	"bufio"
	"context"
	"io"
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

func Test_launch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された環境変数とロックで動くRunnerを作る", func(t *testing.T) {
			t.Parallel()

			lock := lockFile(t)

			assert.Equal(t, silent{environ: []string{"A=1"}, lock: lock}, launch([]string{"A=1"}, lock))
		})
	})
}

func Test_silent_Output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された場所と環境変数で実行し、標準エラーを捨てる", func(t *testing.T) {
			t.Parallel()

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			got, err := silent{environ: []string{"A=1", "PATH=" + os.Getenv("PATH")}}.Output(
				t.Context(), dir, []string{"B=2"}, "sh", []string{"-c", `echo 理由 >&2; pwd -P; printf '%s%s%s' "$A" "$B" "$HOME"`},
			)

			require.NoError(t, err)
			assert.Equal(t, dir+"\n12", string(got))
		})

		t.Run("環境変数を渡されなければ、このプロセスのものを使う", func(t *testing.T) {
			t.Parallel()

			got, err := silent{}.Output(t.Context(), t.TempDir(), nil, "sh", []string{"-c", `printf '%s' "$PATH"`})

			require.NoError(t, err)
			assert.Equal(t, os.Getenv("PATH"), string(got))
		})

		t.Run("ロックを子プロセスに持たせる", func(t *testing.T) {
			t.Parallel()

			lock := lockFile(t)

			_, err := silent{lock: lock}.Output(t.Context(), t.TempDir(), nil, "sh", []string{"-c", "echo held >&3"})
			require.NoError(t, err)

			content, err := os.ReadFile(lock.Name())
			require.NoError(t, err)
			assert.Equal(t, "held\n", string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドが無ければ、名前を示して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := silent{}.Output(t.Context(), t.TempDir(), nil, "no-such-command", nil)

			require.ErrorIs(t, err, osexec.ErrNotFound)
			require.ErrorContains(t, err, "no-such-command に失敗しました")
		})
	})
}

func Test_limited_Write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限ちょうどまでためる", func(t *testing.T) {
			t.Parallel()

			l := limited{limit: 3}

			for _, part := range []string{"a", "bc"} {
				n, err := l.Write([]byte(part))
				require.NoError(t, err)
				assert.Equal(t, len(part), n)
			}

			assert.Equal(t, "abc", l.buffer.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を超える書き込みは失敗する", func(t *testing.T) {
			t.Parallel()

			l := limited{limit: 3}

			_, err := l.Write([]byte("abcd"))
			require.ErrorIs(t, err, errOutputLimit)
		})
	})
}

func Test_capture(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を返す", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), osexec.CommandContext(t.Context(), "echo", "a"))

			require.NoError(t, err)
			assert.Equal(t, "a\n", string(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したら、途中までの出力を返さない", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), osexec.CommandContext(t.Context(), "sh", "-c", "echo a; exit 3"))

			require.ErrorContains(t, err, "exit status 3")
			assert.Nil(t, got)
		})

		t.Run("出力が上限を超えたら、失敗して何も返さない", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), osexec.CommandContext(t.Context(), "head", "-c", strconv.Itoa(outputLimit+1), "/dev/zero"))

			require.ErrorIs(t, err, errOutputLimit)
			assert.Nil(t, got)
		})
	})
}

func Test_withoutGit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GIT_で始まるものだけを除き、渡された環境変数を変えない", func(t *testing.T) {
			t.Parallel()

			environ := []string{"GIT_DIR=/other", "PATH=/bin", "GIT_WORK_TREE=/other", "MY_GIT_DIR=a", "GITHUB=b"}

			assert.Equal(t, []string{"PATH=/bin", "MY_GIT_DIR=a", "GITHUB=b"}, withoutGit(environ))
			assert.Equal(t, "GIT_DIR=/other", environ[0])
		})

		t.Run("偽の場所を指す環境変数があっても、-Cの場所を調べる", func(t *testing.T) {
			t.Parallel()

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, osexec.CommandContext(t.Context(), "git", "init", "-q", dir).Run())

			environ := append(withoutGit(os.Environ()), "GIT_DIR=/nonexistent")

			got, err := silent{environ: withoutGit(environ)}.Output(t.Context(), dir, nil, "git", []string{"-C", dir, "rev-parse", "--show-toplevel"})

			require.NoError(t, err)
			assert.Equal(t, dir+"\n", string(got))
		})
	})
}

func lockFile(t *testing.T) *os.File {
	t.Helper()

	file, err := os.Create(filepath.Join(t.TempDir(), "lock"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	return file
}
