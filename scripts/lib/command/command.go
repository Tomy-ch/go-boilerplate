// Package command は、道具が呼び出す外部コマンドを組み立てます。
package command

import (
	"context"
	"os/exec"
	"time"
)

const waitDelay = 5 * time.Second

// New は、name を args で呼び出すコマンドを返します。
// コマンドが終わるか ctx が終わると、子が出力を持ったままでも、待つのは 5 秒までです。残った子は止めません。
func New(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 呼び出すコマンドは、各道具が組み立てた値
	cmd.WaitDelay = waitDelay

	return cmd
}
