// Package worker は、worker 実行のオーケストレーション（常駐・グレースフルストップ）のコアロジックを提供します。
package worker

import (
	"context"
	"time"
)

// StartFunc は、worker を起動して完了チャネルを返す関数の型です。
type StartFunc func(ctx context.Context, name string) <-chan error

// StopFunc は、worker をグレースフルに停止する関数の型です。
type StopFunc func(ctx context.Context) error

// RunWorkerWith は、provide が返す開始・停止関数で worker を実行します。
// grace は停止 context の deadline に用います。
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
func runWorker(ctx context.Context, name string, grace time.Duration, start StartFunc, stop StopFunc) error {
	done := start(ctx, name)

	var (
		runErr      error
		selfStopped bool
	)
	select {
	case runErr = <-done:
		// engine が自走停止（Fatal / unknown worker）。done は消費済み。
		selfStopped = true
	case <-ctx.Done():
	}

	gracefulStop(ctx, grace, stop)

	// 非ブロッキングで default を取ると、drain 中に発生した Fatal を取りこぼし exit 0 になる。
	if !selfStopped {
		runErr = <-done
	}
	return runErr
}

// gracefulStop は、停止開始時点から grace の猶予を与えて後始末を実行します。
// 親の ctx が既にキャンセルされていても停止できるよう、停止用 context はキャンセルだけ切り離して
// （trace/baggage は引き継ぎつつ）作り直します。
// 停止エラーは worker 本体の実行結果（runErr）で返すため、後始末失敗は exit code に含めない。
func gracefulStop(ctx context.Context, grace time.Duration, stop StopFunc) {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	_ = stop(stopCtx)
}
