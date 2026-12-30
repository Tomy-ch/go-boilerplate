// Package exec は、外部プロセス実行の薄いラッパーを提供します。
// os/exec への直接依存を一点に集約し、利用側はインターフェース経由で差し替え可能にします。
package exec

import (
	"bytes"
	"context"
	"os"
	osexec "os/exec"
	"syscall"
	"time"
)

//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

const drainLimit = 5 * time.Second

// Runner は、外部コマンド実行を抽象化するインターフェースです。
type Runner interface {
	// Output は dir をカレントとしてコマンドを実行し、標準出力を返します。
	// env は追加で設定する環境変数（"KEY=VALUE"）で、資格情報を引数に載せず渡す用途に使います。
	// 標準エラーは os.Stderr へ流します。コマンドが非ゼロ終了した場合はエラーを返します。
	Output(ctx context.Context, dir string, env []string, name string, args []string) ([]byte, error)
}

// OS は、オペレーティングシステムのコマンドを実行する Runner の実装です。
type OS struct{}

// Output は、dir をカレントとしてコマンドを実行し、標準出力を返します。
// env は追加で設定する環境変数（"KEY=VALUE"）です。標準エラーは os.Stderr へ流します。コマンドが非ゼロ終了した場合はエラーを返します。
//
// ctx が取り消せるものなら、コマンドは専用のプロセスグループで動きます。ctx が終わったときと、エラーを返すときに、そのグループを強制終了します。
// コマンドが終わった後も子孫が標準出力を開いたままなら、5 秒で待つのをやめてエラーを返します。
func (OS) Output(ctx context.Context, dir string, env []string, name string, args []string) ([]byte, error) {
	var stdout bytes.Buffer
	cmd := osexec.CommandContext(ctx, name, args...) //nolint:gosec // name/args は呼び出し側で固定された信頼値
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	cancelable := ctx.Done() != nil
	if cancelable {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return killGroup(cmd.Process) }
		cmd.WaitDelay = drainLimit
	}
	err := cmd.Run()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// コマンドを回収した後の取り消しでは Cancel が呼ばれないので、残った子孫はここで止める。
		if cancelable && cmd.Process != nil {
			_ = killGroup(cmd.Process)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

func killGroup(leader *os.Process) error {
	if err := syscall.Kill(-leader.Pid, syscall.SIGKILL); err != nil {
		return leader.Kill()
	}
	return nil
}
