package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// cleanRelay は、起動のログを出し、SIGTERM で停止のログを出して 0 で終わる。
	cleanRelay = `trap 'echo "Application stopped"; exit 0' TERM
echo "Application started"
while :; do sleep 0.01; done`
	// failingRelay は、停止のログを出すが、3 で終わる。
	failingRelay = `trap 'echo "Application stopped"; exit 3' TERM
echo "Application started"
while :; do sleep 0.01; done`
	// crashingRelay は、起動のログを出した後、SIGTERM を待たずに終わる。
	crashingRelay = `echo "Application started"; sleep 0.3; exit 1`
	// prematureRelay は、起動の直後に停止のログを出し、SIGTERM では 0 で終わる。
	prematureRelay = `trap 'exit 0' TERM
printf 'Application started\nApplication stopped\n'
while :; do sleep 0.01; done`
	// silentRelay は、停止のログを出さずに 0 で終わる。
	silentRelay = `trap 'exit 0' TERM
echo "Application started"
while :; do sleep 0.01; done`
	// stubbornRelay は、SIGTERM を無視する。
	stubbornRelay = `trap '' TERM
echo "Application started"
while :; do sleep 0.01; done`
	// stuckRelay は、起動のログを出さずに動き続ける。
	stuckRelay = `while :; do sleep 0.01; done`
	// brokenRelay は、起動の前に終わる。
	brokenRelay = `echo "failed to ping DB" >&2; exit 1`
)

// patient は、期待どおりに進む relay を待つための設定。
func patient() bootCheck {
	return bootCheck{
		startTimeout: 30 * time.Second,
		pollInterval: 10 * time.Millisecond,
		settleTime:   100 * time.Millisecond,
		stopTimeout:  30 * time.Second,
	}
}

// withPID は、自分のプロセスの番号を pidPath に書いてから script を続けるスクリプトを返します。
func withPID(pidPath, script string) string {
	return "echo $$ > '" + pidPath + "'\n" + script
}

// bootWithin は、script の relay を boot で確かめ、その結果を返します。
// boot が relay を止め損ねて待ち続けたら、1 分で止めて試験を失敗させます。
func bootWithin(t *testing.T, check bootCheck, script string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	err := check.boot(ctx, logFile(t), "sh", "-c", script)
	require.NoError(t, ctx.Err(), "boot が relay を止めなかった")

	return err
}

// requireExited は、pidPath に番号を書いたプロセスが、もう無いことを確かめます。
func requireExited(t *testing.T, pidPath string) {
	t.Helper()

	content, err := os.ReadFile(pidPath) //nolint:gosec // テストの一時フォルダの中
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	require.NoError(t, err)
	require.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH)
}

// logFile は、relay の出力を受けるファイルのパスを返します。
func logFile(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "relay.log")
}

// relayBinary は、script を実行するファイルを作り、そのパスを返します。
func relayBinary(t *testing.T, script string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "relay")

	// 書き込み用に開いている間に別の fork が起きると、実行が ETXTBSY で失敗する。
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho \"args($#): $*\"\n"+script+"\n"), 0o700)) //nolint:gosec // 実行するためのファイル

	return path
}

//nolint:paralleltest // TMPDIR をプロセスの環境で渡すため並列にできない
func Test_run(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("起動して正常に止まれば、チャネルを渡し、出力と成功を出して 0 を返す", func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{relayBinary(t, cleanRelay), "realtime"}, &stdout, &stderr)

			assert.Equal(t, 0, code)
			assert.Contains(t, stdout.String(), "args(2): outbox-relay --channel=realtime\n")
			assert.Contains(t, stdout.String(), "OK: the realtime relay booted")
			assert.Empty(t, stderr.String())
		})

		t.Run("http を渡せば、http のチャネルで起動する", func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{relayBinary(t, cleanRelay), "http"}, &stdout, &stderr)

			assert.Equal(t, 0, code)
			assert.Contains(t, stdout.String(), "args(2): outbox-relay --channel=http\n")
			assert.Contains(t, stdout.String(), "OK: the http relay booted")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("起動に失敗したら、その出力と理由を出して 1 を返す", func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{relayBinary(t, brokenRelay), "http"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.Contains(t, stdout.String(), "failed to ping DB")
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "FAIL: "+errExitedEarly.Error())
		})

		t.Run("引数が足りなければ、使い方を出して 2 を返す", func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{"relay"}, &stdout, &stderr)

			assert.Equal(t, exitUsage, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "usage:")
		})

		t.Run("引数が多ければ、使い方を出して 2 を返す", func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{"relay", "http", "extra"}, &stdout, &stderr)

			assert.Equal(t, exitUsage, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "usage:")
		})

		t.Run("一時フォルダを作れなければ、relay を起動せずに 1 を返す", func(t *testing.T) {
			binary := relayBinary(t, cleanRelay)
			t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "none"))

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{binary, "http"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "no such file or directory")
		})
	})
}

func Test_newBootCheck(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アプリの停止の猶予より長く待ち、合計は workflow の上限の 200 秒より余裕を持って短い", func(t *testing.T) {
			t.Parallel()

			got := newBootCheck()

			assert.Equal(t, 90*time.Second, got.startTimeout)
			assert.Equal(t, 2*time.Second, got.settleTime)
			assert.Greater(t, got.stopTimeout, 65*time.Second)
			assert.Less(t, got.startTimeout+got.settleTime+got.stopTimeout, 180*time.Second)
		})
	})
}

func Test_bootCheck_boot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動し、停止のログを出して 0 で終われば、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, patient().boot(t.Context(), logFile(t), "sh", "-c", cleanRelay))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の前に終わったら、待ち切らずに失敗とする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, patient().boot(t.Context(), logFile(t), "sh", "-c", brokenRelay), errExitedEarly)
		})

		t.Run("起動のログの直後に終わったら、SIGTERM を送らずに失敗とする", func(t *testing.T) {
			t.Parallel()

			check := patient()
			check.settleTime = 30 * time.Second

			require.ErrorIs(t, check.boot(t.Context(), logFile(t), "sh", "-c", crashingRelay), errExitedEarly)
		})

		t.Run("SIGTERM の前に停止のログが出たら、止めてから失敗とする", func(t *testing.T) {
			t.Parallel()

			pidPath := filepath.Join(t.TempDir(), "pid")

			require.ErrorIs(t, bootWithin(t, patient(), withPID(pidPath, prematureRelay)), errStoppedEarly)
			requireExited(t, pidPath)
		})

		t.Run("起動のログが出なければ、止めてから失敗とする", func(t *testing.T) {
			t.Parallel()

			pidPath := filepath.Join(t.TempDir(), "pid")
			check := patient()
			check.startTimeout = 5 * time.Second

			require.ErrorIs(t, bootWithin(t, check, withPID(pidPath, stuckRelay)), errNeverStarted)
			requireExited(t, pidPath)
		})

		t.Run("停止のログが無ければ、0 で終わっても失敗とする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, patient().boot(t.Context(), logFile(t), "sh", "-c", silentRelay), errNoStopMessage)
		})

		t.Run("停止のログがあっても、0 以外で終わったら失敗とし、終了コードを示す", func(t *testing.T) {
			t.Parallel()

			err := patient().boot(t.Context(), logFile(t), "sh", "-c", failingRelay)

			require.ErrorIs(t, err, errStopStatus)
			assert.ErrorContains(t, err, "exit status 3")
		})

		t.Run("SIGTERM で終わらなければ、強制終了して失敗とする", func(t *testing.T) {
			t.Parallel()

			pidPath := filepath.Join(t.TempDir(), "pid")
			check := patient()
			check.stopTimeout = 50 * time.Millisecond

			require.ErrorIs(t, bootWithin(t, check, withPID(pidPath, stubbornRelay)), errNeverStopped)
			requireExited(t, pidPath)
		})

		t.Run("実行ファイルが無ければ失敗とする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, patient().boot(t.Context(), logFile(t), filepath.Join(t.TempDir(), "none")), os.ErrNotExist)
		})

		t.Run("ログのファイルを作れなければ失敗とする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, patient().boot(t.Context(), filepath.Join(t.TempDir(), "none", "relay.log"), "sh"), os.ErrNotExist)
		})
	})
}

func Test_bootCheck_waitStarted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動のログがあれば、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			path := logFile(t)
			require.NoError(t, os.WriteFile(path, []byte("INFO\tApplication started\n"), 0o600))

			require.NoError(t, bootCheck{}.waitStarted(path, make(chan exitResult)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のログだけで上限に達したら失敗とする", func(t *testing.T) {
			t.Parallel()

			path := logFile(t)
			require.NoError(t, os.WriteFile(path, []byte("INFO\tApplication stopped\n"), 0o600))

			require.ErrorIs(t, bootCheck{}.waitStarted(path, make(chan exitResult)), errNeverStarted)
		})
	})
}

func Test_bootCheck_stop(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SIGTERM を送る前に終わっていたら、0 で終わっていても失敗とする", func(t *testing.T) {
			t.Parallel()

			process, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 0"}, &os.ProcAttr{})
			require.NoError(t, err)
			_, err = process.Wait()
			require.NoError(t, err)

			require.ErrorIs(t, patient().stop(process, make(chan exitResult)), errExitedEarly)
		})
	})
}

func Test_logged(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, logged(logFile(t), startedMessage))
		})
	})
}
