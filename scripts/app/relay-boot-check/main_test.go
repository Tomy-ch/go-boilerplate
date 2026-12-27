package main

import (
	"bytes"
	"os"
	"path/filepath"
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
	return bootCheck{attempts: 1000, interval: 10 * time.Millisecond, stopTimeout: 10 * time.Second}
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

	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho \"args: $*\"\n"+script+"\n"), 0o700)) //nolint:gosec // 実行するためのファイル

	return path
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動して正常に止まれば、チャネルを渡し、出力と成功を出して 0 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{relayBinary(t, cleanRelay), "realtime"}, &stdout, &stderr)

			assert.Equal(t, 0, code)
			assert.Contains(t, stdout.String(), "args: outbox-relay --channel=realtime\n")
			assert.Contains(t, stdout.String(), "OK: the realtime relay booted")
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動に失敗したら、その出力と理由を出して 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{relayBinary(t, brokenRelay), "http"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.Contains(t, stdout.String(), "failed to ping DB")
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "FAIL: "+errExitedEarly.Error())
		})

		t.Run("引数が足りなければ、使い方を出して 2 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), []string{"relay"}, &stdout, &stderr)

			assert.Equal(t, exitUsage, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "usage:")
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

		t.Run("起動のログが出なければ、止めてから失敗とする", func(t *testing.T) {
			t.Parallel()

			check := patient()
			check.attempts = 3

			require.ErrorIs(t, check.boot(t.Context(), logFile(t), "sh", "-c", stuckRelay), errNeverStarted)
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

			check := patient()
			check.stopTimeout = 50 * time.Millisecond

			require.ErrorIs(t, check.boot(t.Context(), logFile(t), "sh", "-c", stubbornRelay), errNeverStopped)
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

			require.NoError(t, bootCheck{attempts: 1}.waitStarted(path, make(chan error)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のログだけで上限に達したら失敗とする", func(t *testing.T) {
			t.Parallel()

			path := logFile(t)
			require.NoError(t, os.WriteFile(path, []byte("INFO\tApplication stopped\n"), 0o600))

			require.ErrorIs(t, bootCheck{attempts: 2}.waitStarted(path, make(chan error)), errNeverStarted)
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

			require.ErrorIs(t, patient().stop(process, make(chan error)), errExitedEarly)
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
