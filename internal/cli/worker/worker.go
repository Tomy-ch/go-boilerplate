// Package worker は、worker 実行のオーケストレーション（常駐・グレースフルストップ）のコアロジックを提供します。
package worker

import (
	"context"
	"time"

	"go-boilerplate/pkg/xerrors"
)

var errResultTimeout = xerrors.Wrap(context.DeadlineExceeded, "worker did not report its result within the shutdown grace")

// StartFunc は、worker を起動して完了チャネルを返す関数の型です。
type StartFunc func(ctx context.Context, name string) <-chan error

// StopFunc は、worker をグレースフルに停止する関数の型です。
type StopFunc func(ctx context.Context) error

// RunWorkerWith は、provide が返す開始・停止関数で worker を実行します。
// grace は、停止の開始から、停止処理と実行結果の待ちを終えるまでの上限です。
func RunWorkerWith(
	ctx context.Context,
	name string,
	grace time.Duration,
	provide func() (StartFunc, StopFunc),
) error {
	start, stop := provide()
	return runWorker(ctx, name, grace, start, stop)
}

// runWorker は、worker を起動し、ctx の完了または engine 自走停止でグレースフルに停止します。
// 停止の開始から grace を過ぎても実行結果が届かなければ errResultTimeout を返します。
// stop の失敗は戻り値に含めません。
func runWorker(ctx context.Context, name string, grace time.Duration, start StartFunc, stop StopFunc) error {
	done := start(ctx, name)

	var (
		runErr      error
		selfStopped bool
	)
	select {
	case runErr = <-done:
		// engine が自走停止。done は消費済み。
		selfStopped = true
	case <-ctx.Done():
	}

	// 親の ctx は既にキャンセルされていることがあるため、キャンセルだけ切り離す（trace/baggage は引き継ぐ）。
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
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
