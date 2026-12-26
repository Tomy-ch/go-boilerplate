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
)

// commandTimeout は、テストが起動するコマンド 1 つにかける時間の上限。
const commandTimeout = time.Minute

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

// execute は、コマンドを最後まで走らせます。0 以外の終了はエラーにせず、起動できないか、時間切れのときだけエラーを返します。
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

	err := cmd.Run()
	if ctx.Err() != nil {
		return result{}, ctx.Err()
	}

	if cmd.ProcessState == nil {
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

// writeFile は、親フォルダごとファイルを作ります。
func writeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// readFile は、ファイルの内容を返します。
func readFile(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path) //nolint:gosec // テストの中で組み立てたパスだけ
	require.NoError(t, err)

	return string(content)
}
