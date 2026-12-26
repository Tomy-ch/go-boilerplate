package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// errExit は、起動したプロセスが 0 以外で終わったことの代わりに使う失敗。
var errExit = xerrors.New("exit status 1")

// calledFile は、checkout のアプリケーションが起動したときに残すファイルの名前。
const calledFile = "called"

// checkout は、受け取った引数と output を書いて status で終わるアプリケーションを作り、そのパスを返します。
func checkout(t *testing.T, status int, output string) string {
	t.Helper()

	source := `package main

import (
	"os"
	"strings"
)

func main() {
	_ = os.WriteFile("` + calledFile + `", nil, 0o600)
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

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない名前が拒まれたら、出力と成功を出して 0 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			root := checkout(t, 1, "unknown job: x")
			code := run(t.Context(), root, []string{"job"}, &stdout, &stderr)

			assert.Equal(t, 0, code)
			assert.Contains(t, stdout.String(), "----- job output -----\nargs: job __ci_boot_check_no_such_job__\nunknown job: x\n")
			assert.Contains(t, stdout.String(),
				"\n------------------------\nOK: the job entrypoint booted (DI / DB constructed) and correctly rejected an unknown job\n")
			assert.Empty(t, stderr.String())
			assert.FileExists(t, filepath.Join(root, calledFile))
		})

		t.Run("worker でも、知らない名前が拒まれたら 0 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), checkout(t, 1, "unknown worker: x"), []string{"worker"}, &stdout, &stderr)

			assert.Equal(t, 0, code, stderr.String())
			assert.Contains(t, stdout.String(), "OK: the worker entrypoint booted")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の起動エラーで終わったら、その出力を見せて 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), checkout(t, 1, "failed to ping DB"), []string{"worker"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.Contains(t, stdout.String(), "failed to ping DB")
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "not via the 'unknown worker' path")
		})

		t.Run("job の拒否の文言があっても、0 で終わったら 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), checkout(t, 0, "unknown job: x"), []string{"job"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "exit 0 returned for an unknown job")
		})

		t.Run("worker の拒否の文言があっても、0 で終わったら 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), checkout(t, 0, "unknown worker: x"), []string{"worker"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "exit 0 returned for an unknown worker")
		})

		t.Run("job の確認で worker の拒否が出たら 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), checkout(t, 1, "unknown worker: x"), []string{"job"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.NotContains(t, stdout.String(), "OK:")
			assert.Contains(t, stderr.String(), "not via the 'unknown job' path")
		})

		t.Run("go を起動できなければ、その理由を出して 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			code := run(t.Context(), filepath.Join(t.TempDir(), "missing"), []string{"job"}, &stdout, &stderr)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr.String(), "no such file or directory")
		})

		t.Run("入口が無ければ、使い方を出し、起動せずに 2 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			root := checkout(t, 0, "")
			code := run(t.Context(), root, nil, &stdout, &stderr)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "usage:")
			assert.NoFileExists(t, filepath.Join(root, calledFile))
		})

		t.Run("知らない入口なら、使い方を出し、起動せずに 2 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			root := checkout(t, 0, "")
			code := run(t.Context(), root, []string{"server"}, &stdout, &stderr)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "usage:")
			assert.NoFileExists(t, filepath.Join(root, calledFile))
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
