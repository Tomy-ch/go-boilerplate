// Package server は、サーバー起動・グレースフルシャットダウンのコアロジックを提供します。
package server

import (
	"context"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

// StartMetricsAndResolveStop は、本番モードでない場合のみ補助メトリクスサーバーを起動し、その停止関数を返します。
// 本番モードでは起動せず nil を返します（[AppFuncs] の StopMetrics にそのまま渡せます）。
func StartMetricsAndResolveStop(appCfg *config.ApplicationConfig, newMetrics func() (func(), func(context.Context))) func(context.Context) {
	if appCfg.IsProductionMode() {
		return nil
	}
	startMetrics, stopMetrics := newMetrics()
	startMetrics()
	return stopMetrics
}

// AppFuncs は、RunServer が駆動する起動・停止の関数です。
type AppFuncs struct {
	// Start は、アプリ本体を起動します。
	Start func(context.Context) error
	// Stop は、アプリ本体を停止します。
	Stop func(context.Context) error
	// StopMetrics は、補助サーバーを停止します。nil なら停止は不要です。
	StopMetrics func(context.Context)
}

// RunServer は、アプリ本体を起動し、ctx のキャンセル（終了シグナル）を受けてからグレースフルシャットダウンを行います。
// 起動の途中のシグナルでは起動を打ち切らず、終わるのを待ってから停止します。どちらも grace の期限までです。
// 起動前に ctx が終わっていれば起動しません。起動しなかったときと起動に失敗したときは、app.Stop を呼ばずにエラーを返します。
func RunServer(ctx context.Context, grace *StopGrace, app AppFuncs) error {
	err := ctx.Err()
	if err == nil {
		err = startWithinGrace(ctx, grace, app.Start)
	}

	if err == nil {
		<-ctx.Done()
	}

	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()

	if app.StopMetrics != nil {
		app.StopMetrics(stopCtx)
	}

	if err != nil {
		return err
	}

	return app.Stop(stopCtx)
}

// startWithinGrace は、シグナルから切り離した context で start を呼びます。その context は grace の期限にだけ終わります。
// start がエラーを返すと、戻り値は grace に記録済みの失敗も含み、期限切れなら context.DeadlineExceeded も含みます。
func startWithinGrace(ctx context.Context, grace *StopGrace, start func(context.Context) error) error {
	startCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()

	returned := make(chan struct{})
	watched := make(chan struct{})

	go func() {
		defer close(watched)
		cancelAtDeadline(ctx, grace, returned, cancel)
	}()

	err := start(startCtx)
	returnedAt := time.Now()

	close(returned)
	<-watched

	if err == nil {
		return nil
	}

	errs := []error{err}
	if grace.expiredBy(returnedAt) {
		errs = append(errs, xerrors.Wrap(context.DeadlineExceeded, "stop grace expired before startup returned"))
	}

	for _, failure := range grace.recorded() {
		if !xerrors.Is(err, failure) {
			errs = append(errs, failure)
		}
	}

	return xerrors.Join(errs...)
}

// cancelAtDeadline は、ctx の終了か grace の開始を待ち、grace の期限に cancel を呼びます。returned が閉じれば待たずに戻ります。
func cancelAtDeadline(ctx context.Context, grace *StopGrace, returned <-chan struct{}, cancel context.CancelFunc) {
	select {
	case <-returned:
		return
	case <-ctx.Done():
	case <-grace.begun:
	}

	timer := time.NewTimer(time.Until(grace.Begin()))
	defer timer.Stop()

	select {
	case <-returned:
	case <-timer.C:
		cancel()
	}
}
