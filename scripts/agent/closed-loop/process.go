package main

import (
	"bytes"
	"context"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

const (
	// drainLimit は、子プロセスが終わるか止められたあと、出力の口が閉じるのを待つ上限です。超えると失敗とします。
	drainLimit = 5 * time.Second

	// outputLimit は、子プロセスの標準出力の上限（バイト）です。
	outputLimit = 32 << 20
)

var errOutputLimit = xerrors.New("出力が上限を超えました")

// feeder は、dir で name を実行し、標準入力に input を渡して、標準出力を返します。
type feeder func(ctx context.Context, dir, input, name string, args ...string) (string, error)

// launcher は、environ の環境変数で動き、lock を子プロセスにも持たせる Runner を作ります。environ が nil なら
// このプロセスの環境変数を使い、lock が nil なら何も持たせません。
type launcher func(environ []string, lock *os.File) exec.Runner

// limited は、limit バイトまでを buffer にためます。超える書き込みは失敗し、err に残り、stop を呼びます。
type limited struct {
	buffer bytes.Buffer
	limit  int
	stop   func() error
	err    error
}

// silent は、標準エラーを捨てる Runner です。フックから動いたときに端末へ出さないために使います。
type silent struct {
	environ []string
	lock    *os.File
}

// feed は、feeder の実体です。標準エラーは記録の中身を含みうるので、出力にもエラーにも残しません。
func feed(ctx context.Context, dir, input, name string, args ...string) (string, error) {
	cmd := osexec.CommandContext(ctx, name, args...) //nolint:gosec // name と args は呼び出し側の固定語
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)

	out, err := capture(ctx, cmd)

	return string(out), err
}

func (l *limited) Write(p []byte) (int, error) {
	if l.buffer.Len()+len(p) > l.limit {
		l.err = errOutputLimit
		_ = l.stop()

		return 0, l.err
	}

	return l.buffer.Write(p)
}

func launch(environ []string, lock *os.File) exec.Runner {
	return silent{environ: environ, lock: lock}
}

// Output は、dir で name を実行し、標準出力を返します。標準エラーは捨てます。
func (s silent) Output(ctx context.Context, dir string, env []string, name string, args []string) ([]byte, error) {
	environ := s.environ
	if environ == nil {
		environ = os.Environ()
	}

	cmd := osexec.CommandContext(ctx, name, args...) //nolint:gosec // name は固定語で、args はシェルを通らない
	cmd.Dir = dir
	cmd.Env = slices.Concat(environ, env)

	if s.lock != nil {
		cmd.ExtraFiles = []*os.File{s.lock}
	}

	return capture(ctx, cmd)
}

// capture は、cmd を実行して標準出力を返します。ctx が終われば、孫プロセスも含めて止めます。子は別のプロセス
// グループで動き、端末の中断が届かないので、呼び出し側は信号で ctx を終える必要があります。
func capture(ctx context.Context, cmd *osexec.Cmd) ([]byte, error) {
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	out := limited{limit: outputLimit, stop: kill}

	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = kill
	cmd.WaitDelay = drainLimit

	started, ran := ctx.Err(), cmd.Run()
	if err := xerrors.Join(started, out.err, ran, ctx.Err()); err != nil {
		return nil, xerrors.Wrap(err, cmd.Args[0]+" に失敗しました")
	}

	return out.buffer.Bytes(), nil
}

// withoutGit は、environ から GIT_ で始まる環境変数を除きます。
func withoutGit(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
}
