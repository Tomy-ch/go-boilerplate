package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// errExit は、起動したプロセスが 0 以外で終わったことの代わりに使う失敗。
var errExit = xerrors.New("exit status 1")

// checkout は、受け取った引数と output を書いて status で終わるアプリケーションを作り、そのパスを返します。
func checkout(t *testing.T, status int, output string) string {
	t.Helper()

	source := `package main

import (
	"os"
	"strings"
)

func main() {
	_, _ = os.Stdout.WriteString("args: " + strings.Join(os.Args[1:], " ") + "\n")
	_, _ = os.Stderr.WriteString(` + strconv.Quote(output+"\n") + `)
	os.Exit(` + strconv.Itoa(status) + `)
}
`

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bootcheck\n\ngo 1.25\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "cmd"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmd", "main.go"), []byte(source), 0o600))

	return dir
}

// callsFile は、stubGo の go が、受け取った引数を 1 行ずつ残すファイルの名前。
const callsFile = "calls"

// outcome は、run の結果と、go が受け取った引数。
type outcome struct {
	code   int
	stdout string
	stderr string
	calls  string
}

// stubGo は、引数を callsFile に残し、output を書いて status で終わる go を置いたフォルダを返します。
func stubGo(t *testing.T, status int, output string) string {
	t.Helper()

	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"${0%/*}/" + callsFile + "\"\nprintf '%s\\n' '" + output + "' >&2\nexit " +
		strconv.Itoa(status) + "\n"

	// 書き込み用に開いている間に別の fork が起きると、実行が ETXTBSY で失敗する。
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700)) //nolint:gosec // 実行するためのファイル

	return dir
}

// runWithGo は、PATH を goDir だけにして run を呼びます。
func runWithGo(t *testing.T, goDir string, args ...string) outcome {
	t.Helper()
	t.Setenv("PATH", goDir)

	var stdout, stderr bytes.Buffer

	code := run(t.Context(), t.TempDir(), args, &stdout, &stderr)

	calls, err := os.ReadFile(filepath.Join(goDir, callsFile)) //nolint:gosec // テストの一時フォルダの中
	if !xerrors.Is(err, fs.ErrNotExist) {
		require.NoError(t, err)
	}

	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String(), calls: string(calls)}
}

//nolint:paralleltest // PATH をプロセスの環境で渡すため並列にできない
func Test_run(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("job が知らない名前を拒んだら、出力と成功を出して 0 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown job: x"), "job")

			assert.Equal(t, 0, got.code)
			assert.Equal(t, "run ./cmd/ job __ci_boot_check_no_such_job__\n", got.calls)
			assert.Equal(t, "----- job output -----\nunknown job: x\n------------------------\n"+
				"OK: the job entrypoint booted (DI / DB constructed) and correctly rejected an unknown job\n", got.stdout)
			assert.Empty(t, got.stderr)
		})

		t.Run("worker が知らない名前を拒んだら、出力と成功を出して 0 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown worker: x"), "worker")

			assert.Equal(t, 0, got.code)
			assert.Equal(t, "run ./cmd/ worker __ci_boot_check_no_such_worker__\n", got.calls)
			assert.Equal(t, "----- worker output -----\nunknown worker: x\n------------------------\n"+
				"OK: the worker entrypoint booted (DI / DB constructed) and correctly rejected an unknown worker\n", got.stdout)
			assert.Empty(t, got.stderr)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("job の拒否の文言があっても、0 で終わったら 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 0, "unknown job: x"), "job")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "unknown job: x")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "exit 0 returned for an unknown job")
		})

		t.Run("worker の拒否の文言があっても、0 で終わったら 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 0, "unknown worker: x"), "worker")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "unknown worker: x")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "exit 0 returned for an unknown worker")
		})

		t.Run("job が別の起動エラーで終わったら、その出力を見せて 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "failed to ping DB"), "job")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "failed to ping DB")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "not via the 'unknown job' path")
		})

		t.Run("worker が別の起動エラーで終わったら、その出力を見せて 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "failed to ping DB"), "worker")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "failed to ping DB")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "not via the 'unknown worker' path")
		})

		t.Run("job の確認で worker の拒否が出たら 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown worker: x"), "job")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "unknown worker: x")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "not via the 'unknown job' path")
		})

		t.Run("worker の確認で job の拒否が出たら 1 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown job: x"), "worker")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stdout, "unknown job: x")
			assert.NotContains(t, got.stdout, "OK:")
			assert.Contains(t, got.stderr, "not via the 'unknown worker' path")
		})

		t.Run("go を起動できなければ、その理由を出して 1 を返す", func(t *testing.T) {
			got := runWithGo(t, t.TempDir(), "job")

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stderr, "executable file not found")
		})

		t.Run("入口が無ければ、使い方を出し、go を呼ばずに 2 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown job: x"))

			assert.Equal(t, 2, got.code)
			assert.Empty(t, got.calls)
			assert.Empty(t, got.stdout)
			assert.Contains(t, got.stderr, "usage:")
		})

		t.Run("知らない入口なら、使い方を出し、go を呼ばずに 2 を返す", func(t *testing.T) {
			got := runWithGo(t, stubGo(t, 1, "unknown job: x"), "server")

			assert.Equal(t, 2, got.code)
			assert.Empty(t, got.calls)
			assert.Empty(t, got.stdout)
			assert.Contains(t, got.stderr, "usage:")
		})
	})
}

func Test_boot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない worker の名前を渡し、2 つの出力を合わせて返す", func(t *testing.T) {
			t.Parallel()

			output, err := boot(t.Context(), checkout(t, 0, "unknown worker: x"), "worker")

			require.NoError(t, err)
			assert.Equal(t, "args: worker __ci_boot_check_no_such_worker__\nunknown worker: x", output)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 以外で終わったら、出力とエラーの両方を返す", func(t *testing.T) {
			t.Parallel()

			output, err := boot(t.Context(), checkout(t, 1, "unknown job: x"), "job")

			require.ErrorContains(t, err, "exit status 1")
			assert.Contains(t, output, "unknown job: x")
		})
	})
}

func Test_judge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("job が知らない名前を拒んで終わったら、理由を返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, judge("job", "unknown job: x", errExit))
		})

		t.Run("worker が知らない名前を拒んで終わったら、理由を返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, judge("worker", "unknown worker: x", errExit))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("job の拒否の文言があっても、0 で終わったら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("job", "unknown job: x", nil), "exit 0 returned")
		})

		t.Run("worker の拒否の文言があっても、0 で終わったら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("worker", "unknown worker: x", nil), "exit 0 returned")
		})

		t.Run("job が別の起動エラーで終わったら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("job", "failed to ping DB", errExit), "not via the 'unknown job' path")
		})

		t.Run("worker が別の起動エラーで終わったら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("worker", "failed to ping DB", errExit), "not via the 'unknown worker' path")
		})

		t.Run("job の確認で worker の拒否が出たら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("job", "unknown worker: x", errExit), "not via the 'unknown job' path")
		})

		t.Run("worker の確認で job の拒否が出たら失敗とする", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, judge("worker", "unknown job: x", errExit), "not via the 'unknown worker' path")
		})
	})
}
