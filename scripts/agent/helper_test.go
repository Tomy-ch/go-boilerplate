package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	// commandTimeout は、テストが起動するコマンド 1 つにかける時間の上限。
	commandTimeout = time.Minute

	// outputGrace は、コマンドが終わった後に、出力を開いたままの子孫を待つ時間の上限。
	outputGrace = 10 * time.Second
)

// invocation は、起動するコマンドとその環境。
type invocation struct {
	dir   string
	env   []string
	stdin string
	name  string
	args  []string
}

// result は、コマンドが終わったときの出力と終了コード。
type result struct {
	code   int
	stdout string
	stderr string
}

// execute は、コマンドの出力と終了コードを返します。起動できないか、ctx が終わったか、時間切れか、子孫が出力を
// 閉じないときだけエラーを返します。戻るときには、残った子孫も止めています。
func (i invocation) execute(ctx context.Context) (result, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, i.name, i.args...) //nolint:gosec // コマンドはテストの中の固定値だけ
	cmd.Dir = i.dir
	cmd.Env = i.env
	cmd.Stdin = strings.NewReader(i.stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = outputGrace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	if ctx.Err() != nil {
		return result{}, ctx.Err()
	}

	if cmd.ProcessState == nil || xerrors.Is(err, exec.ErrWaitDelay) {
		return result{}, err
	}

	return result{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}, nil
}

// repositoryFile は、リポジトリの直下からのパスを絶対パスにします。
func repositoryFile(t *testing.T, path string) string {
	t.Helper()

	absolute, err := filepath.Abs(filepath.Join("..", "..", path))
	require.NoError(t, err)

	return absolute
}

// physicalTempDir は、途中にシンボリックリンクを含まない一時フォルダを返します。
func physicalTempDir(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return dir
}

// writeExecutable は、すぐに実行できるファイルを作ります。
func writeExecutable(t *testing.T, path, content string) {
	t.Helper()

	// 書き込み用に開いている間に別のテストが fork すると、子が記述子を持ち続け、実行が ETXTBSY で失敗する。
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	require.NoError(t, os.WriteFile(path, []byte(content), 0o700)) //nolint:gosec // 実行するためのファイル
}
