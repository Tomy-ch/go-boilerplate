// Package server は、サーバー起動・グレースフルシャットダウンのコアロジックを提供します。
package server

import (
	"context"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

// AppFuncs は、RunServer が駆動する起動・停止の関数です。
type AppFuncs struct {
	// Start は、アプリ本体を起動します。
	Start func(context.Context) error
	// Stop は、アプリ本体を停止します。
	Stop func(context.Context) error
	// StopMetrics は、補助サーバーを停止します。nil なら停止は不要です。
	StopMetrics func(context.Context)
}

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

// RunServer は、アプリ本体を起動し、ctx のキャンセル（終了シグナル）を受けてからグレースフルシャットダウンを行います。
// 起動の途中のシグナルでは app.Start を打ち切らず、戻るのを待ちます。app.Start と app.Stop に渡す context は、grace の期限で終わります。
// app.Start が [StopGrace.StopRequested] の理由だけを返し、記録済みの失敗も期限切れも無ければ、app.Stop を呼ばずに nil を返します。
// 起動前に ctx が終わっていれば起動しません。このときと起動に失敗したときは、app.Stop を呼ばずにエラーを返します。
func RunServer(ctx context.Context, grace *StopGrace, app AppFuncs) error {
	started := false

	err := ctx.Err()
	if err == nil {
		started, err = startWithinGrace(ctx, grace, app.Start)
	}

	if started {
		<-ctx.Done()
	}

	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()

	if app.StopMetrics != nil {
		app.StopMetrics(stopCtx)
	}

	if !started {
		return err
	}

	return app.Stop(stopCtx)
}

// startWithinGrace は、シグナルから切り離した context で start を呼びます。その context は grace の期限にだけ終わります。
// 起動を終えたかを返します。停止の求めで起動をやめ、記録済みの失敗も期限切れも無いときは false と nil です。
// 起動に失敗すると、エラーは grace に記録済みの失敗も含み、期限切れなら context.DeadlineExceeded も含みます。
func startWithinGrace(ctx context.Context, grace *StopGrace, start func(context.Context) error) (bool, error) {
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
		return true, nil
	}

	expired, failures := grace.expiredBy(returnedAt), grace.recorded()
	// 引数の順は逆にしない。err に片付けの失敗が加わっていれば、理由だけとはみなさない。
	if !expired && len(failures) == 0 && xerrors.Is(stopRequestedError{}, err) {
		return false, nil
	}

	errs := []error{err}
	if expired {
		errs = append(errs, xerrors.Wrap(context.DeadlineExceeded, "stop grace expired before startup returned"))
	}

	for _, failure := range failures {
		if !xerrors.Is(err, failure) {
			errs = append(errs, failure)
		}
	}

	return false, xerrors.Join(errs...)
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
