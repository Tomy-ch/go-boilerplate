// Package outbox は、outbox relay の起動・グレースフルシャットダウンと replay 実行のコアロジックを提供します。
package outbox

import (
	"context"

	"go-boilerplate/internal/cli/stopgrace"
)

// RunRelay は、relay アプリを起動し、ctx のキャンセル（終了シグナル）を受けてからグレースフルシャットダウンを行います。
// 起動の途中のシグナルでは startApp を打ち切らず、戻るのを待ちます。startApp と stopApp に渡す context は、遅くとも grace の期限で終わります。
// startApp が [stopgrace.Grace.StopRequested] の理由だけを返し、記録済みの失敗も期限切れも無ければ、stopApp を呼ばずに nil を返します。
// 起動前に ctx が終わっていれば起動しません。このときと起動に失敗したときは、stopApp を呼ばずにエラーを返します。
func RunRelay(
	ctx context.Context,
	grace *stopgrace.Grace,
	startApp func(context.Context) error,
	stopApp func(context.Context) error,
) error {
	started, err := grace.Start(ctx, startApp)
	if !started {
		return err
	}

	<-ctx.Done()

	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()

	return stopApp(stopCtx)
}
