package main

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// drainLimit は、子プロセスが終わるか止められたあと、出力の口が閉じるのを待つ上限です。超えると feed は失敗します。
const drainLimit = 5 * time.Second

// feeder は、dir で name を実行し、標準入力に input を渡して、標準出力を返します。
type feeder func(ctx context.Context, dir, input, name string, args ...string) (string, error)

// feed は、feeder の実体です。ctx が終われば、孫プロセスも含めて止めます。標準エラーは記録の中身を含みうるので、
// 出力にもエラーにも残しません。子は別のプロセスグループで動き、端末の中断が届かないので、呼び出し側は信号で ctx を
// 終える必要があります。
func feed(ctx context.Context, dir, input, name string, args ...string) (string, error) {
	var out strings.Builder

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // name と args は呼び出し側の固定語
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = drainLimit

	if err := xerrors.Join(ctx.Err(), cmd.Run(), ctx.Err()); err != nil {
		return "", xerrors.Wrap(err, name+" に失敗しました")
	}

	return out.String(), nil
}
