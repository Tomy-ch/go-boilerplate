package main

import (
	"context"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/send"
	"go-boilerplate/scripts/agent/closed-loop/window"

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

		t.Run("渡した側がロックを閉じても、渡した先のプロセスが残る間は、次の送出を始めさせない", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(t.TempDir())

			lock, err := send.Lock(records)
			require.NoError(t, err)

			dir := t.TempDir()

			_, err = silent{lock: lock}.Output(t.Context(), dir, nil, "sh", []string{
				"-c", "(i=0; while [ ! -e release ] && [ $i -lt 200 ]; do i=$((i+1)); sleep 0.1; done) >/dev/null 2>&1 &",
			})
			require.NoError(t, err)
			require.NoError(t, lock.Close())

			_, err = send.Lock(records)
			require.ErrorIs(t, err, send.ErrBusy)

			require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0o600))
			assert.Eventually(t, func() bool {
				next, err := send.Lock(records)

				return err == nil && next.Close() == nil
			}, 20*time.Second, 10*time.Millisecond)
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

		t.Run("失敗しても、標準出力と標準エラーをエラーに載せない", func(t *testing.T) {
			t.Parallel()

			_, err := silent{}.Output(t.Context(), t.TempDir(), nil, "sh", []string{"-c", "echo 子の出力; echo 子の誤り >&2; exit 3"})

			require.EqualError(t, err, "sh に失敗しました: exit status 3")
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

		t.Run("上限を超える書き込みは失敗し、書き手を止める", func(t *testing.T) {
			t.Parallel()

			stopped := 0
			l := limited{limit: 3, stop: func() error { stopped++; return nil }}

			_, err := l.Write([]byte("abcd"))
			require.ErrorIs(t, err, errOutputLimit)
			assert.Equal(t, 1, stopped)
		})
	})
}

func Test_capture(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を返す", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), external(t.Context(), "echo", "a"))

			require.NoError(t, err)
			assert.Equal(t, "a\n", string(got))
		})

		t.Run("32MiBちょうどまでは返す", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), external(t.Context(), "head", "-c", "33554432", "/dev/zero"))

			require.NoError(t, err)
			assert.Len(t, got, 33554432)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したら、途中までの出力を返さない", func(t *testing.T) {
			t.Parallel()

			got, err := capture(t.Context(), external(t.Context(), "sh", "-c", "echo a; exit 3"))

			require.ErrorContains(t, err, "exit status 3")
			assert.Nil(t, got)
		})

		t.Run("出力が32MiBを超えたら、子プロセスが終わるのを待たずに失敗する", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
			defer cancel()

			got, err := capture(ctx, external(ctx, "sh", "-c", "head -c 33554433 /dev/zero; sleep 60"))

			require.ErrorIs(t, err, errOutputLimit)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			assert.Nil(t, got)
		})

		t.Run("中断したら、孫プロセスも残さない", func(t *testing.T) {
			t.Parallel()

			alive, writer, err := os.Pipe()
			require.NoError(t, err)

			defer func() { _ = alive.Close() }()

			require.NoError(t, alive.SetReadDeadline(time.Now().Add(20*time.Second)))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			// writer を閉じるのが起動より後になるよう、標準入力を読んでから知らせる。
			cmd := external(ctx, "sh", "-c", "read -r go; sleep 60 >/dev/null 2>&1 & echo ready >&3; wait")
			cmd.Stdin = strings.NewReader("go\n")
			cmd.ExtraFiles = []*os.File{writer}
			failed := make(chan error, 1)

			go func() {
				_, err := capture(ctx, cmd)
				failed <- err
			}()

			ready := make([]byte, len("ready\n"))
			_, err = io.ReadFull(alive, ready)
			require.NoError(t, err)
			// 読み取りの終わりで孫の終了を確かめるので、テストの側の書き込み口は先に閉じる。
			require.NoError(t, writer.Close())

			cancel()

			_, err = io.Copy(io.Discard, alive)
			require.NoError(t, err, "孫プロセスが残っている")

			select {
			case err := <-failed:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(20 * time.Second):
				require.Fail(t, "中断しても戻らない")
			}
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
			require.NoError(t, external(t.Context(), "git", "init", "-q", dir).Run())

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

func external(ctx context.Context, name string, args ...string) *osexec.Cmd {
	return osexec.CommandContext(ctx, name, args...) //nolint:gosec // name と args はテストが決める
}
