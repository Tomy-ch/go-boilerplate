// Package command は、道具が呼び出す外部コマンドを組み立てます。
package command

import (
	"context"
	"os/exec"
	"time"
)

const waitDelay = 5 * time.Second

// New は、name を args で呼び出すコマンドを返します。
// ctx が終わると、呼び出したコマンドだけを止めます。コマンドが起動した子や孫は止めません。
// ctx かコマンドが終わった後も子や孫が出力を持ったままなら、5 秒で待つのをやめます。
func New(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 呼び出すコマンドは、各道具が組み立てた値
	cmd.WaitDelay = waitDelay

	return cmd
}
