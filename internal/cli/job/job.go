// Package job は、ジョブ実行のコアロジックを提供します。ジョブの完了か待機の中断を受けて、停止処理を行います。
package job

import (
	"context"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/pkg/xerrors"
)

// StartFunc は、ジョブを起動してエラーチャネルを返す関数の型です。
type StartFunc func(ctx context.Context, name string, args []string) <-chan error

// StopFunc は、ジョブをグレースフルに停止する関数の型です。
type StopFunc func(ctx context.Context) error

// RunJobWith は、provide が返す開始・停止関数でジョブを実行し、完了するか、ctx が終了するか、
// timeout を過ぎるまで待ちます。timeout は開始関数が戻ってから計り、0 以下なら期限を設けません。
// 開始関数が戻った時点で結果が届いていれば、中断の理由より優先します。
// 待機を終えると、grace の期限で終わる context で停止し、その失敗をジョブの結果か中断の理由に結合して返します。
func RunJobWith(
	ctx context.Context,
	name string,
	args []string,
	timeout time.Duration,
	grace *stopgrace.Grace,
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
	grace *stopgrace.Grace,
	start StartFunc,
	stop StopFunc,
) error {
	done := start(ctx, name, args)

	// 起動の失敗が、同時に届いた ctx の終了に負けて消えないよう、待つ前に受け取る。
	select {
	case err := <-done:
		return xerrors.Join(err, gracefulStop(ctx, grace, stop))
	default:
	}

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

// gracefulStop は、親キャンセルから切り離し、grace の期限で終わる context で停止処理を行い、その結果を返します。
func gracefulStop(ctx context.Context, grace *stopgrace.Grace, stop StopFunc) error {
	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()
	return stop(stopCtx)
}
