// Package job は、ジョブ実行のコアロジックを提供します。ジョブの完了か待機の中断を受けて、停止処理を行います。
package job

import (
	"context"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// StartFunc は、ジョブを起動してエラーチャネルを返す関数の型です。
type StartFunc func(ctx context.Context, name string, args []string) <-chan error

// StopFunc は、ジョブをグレースフルに停止する関数の型です。
type StopFunc func(ctx context.Context) error

// RunJobWith は、provide が返す開始・停止関数でジョブを実行し、完了するか、ctx が終了するか、
// timeout を過ぎるまで待ちます。timeout は開始関数が戻ってから計り、0 以下なら期限を設けません。
// 待機を終えると、grace を期限とする context で停止し、その失敗をジョブの結果か中断の理由に結合して返します。
func RunJobWith(
	ctx context.Context,
	name string,
	args []string,
	timeout time.Duration,
	grace time.Duration,
	provide func() (StartFunc, StopFunc),
) error {
	start, stop := provide()
	return runJob(ctx, name, args, timeout, grace, start, stop)
}

func runJob(
	ctx context.Context,
	name string,
	args []string,
	timeout time.Duration,
	grace time.Duration,
	start StartFunc,
	stop StopFunc,
) error {
	done := start(ctx, name, args)

	waitCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	select {
	case err := <-done:
		return xerrors.Join(err, gracefulStop(ctx, grace, stop))
	case <-waitCtx.Done():
		return xerrors.Join(waitCtx.Err(), gracefulStop(ctx, grace, stop))
	}
}

// gracefulStop は、親キャンセルから切り離した grace の猶予を停止処理に与え、その結果を返します。
func gracefulStop(ctx context.Context, grace time.Duration, stop StopFunc) error {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	return stop(stopCtx)
}
