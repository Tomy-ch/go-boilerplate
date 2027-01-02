// Package worker は、worker 実行のオーケストレーション（常駐・グレースフルストップ）のコアロジックを提供します。
package worker

import (
	"context"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/pkg/xerrors"
)

var errResultTimeout = xerrors.Wrap(context.DeadlineExceeded, "worker did not report its result within the shutdown grace")

// StartFunc は、worker を起動して完了チャネルを返す関数の型です。
type StartFunc func(ctx context.Context, name string) <-chan error

// StopFunc は、worker をグレースフルに停止する関数の型です。
type StopFunc func(ctx context.Context) error

// RunWorkerWith は、provide が返す開始・停止関数で worker を実行します。
// grace は、起動の失敗後の片付け・停止処理・実行結果の待ちが分け合う猶予です。
func RunWorkerWith(
	ctx context.Context,
	name string,
	grace *stopgrace.Grace,
	provide func() (StartFunc, StopFunc),
) error {
	start, stop := provide()
	return runWorker(ctx, name, grace, start, stop)
}

// runWorker は、worker を起動し、ctx の完了か実行結果の到着を受けてグレースフルに停止します。
// 猶予の期限（[stopgrace.Grace.Begin]）を過ぎても実行結果が届かなければ errResultTimeout を返します。
// stop の失敗は戻り値に含めません。
func runWorker(ctx context.Context, name string, grace *stopgrace.Grace, start StartFunc, stop StopFunc) error {
	done := start(ctx, name)

	var (
		runErr      error
		selfStopped bool
	)
	select {
	case runErr = <-done:
		// 起動を終えなかった start の結果もここに届く。done は消費済み。
		selfStopped = true
	case <-ctx.Done():
	}

	// 親の ctx は既にキャンセルされていることがあるため、キャンセルだけ切り離す（trace/baggage は引き継ぐ）。
	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()
	_ = stop(stopCtx)

	if selfStopped {
		return runErr
	}
	return awaitResult(stopCtx, done)
}

// awaitResult は、ctx の期限まで実行結果を待ちます。届いている結果は、期限切れより優先します。
func awaitResult(ctx context.Context, done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}

	select {
	case err := <-done:
		return err
	default:
		return errResultTimeout
	}
}
