// Package server は、サーバー起動・グレースフルシャットダウンのコアロジックを提供します。
package server

import (
	"context"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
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
// app.Start が [stopgrace.Grace.StopRequested] の理由だけを返し、記録済みの失敗も期限切れも無ければ、app.Stop を呼ばずに nil を返します。
// 起動前に ctx が終わっていれば起動しません。このときと起動に失敗したときは、app.Stop を呼ばずにエラーを返します。
func RunServer(ctx context.Context, grace *stopgrace.Grace, app AppFuncs) error {
	started, err := grace.Start(ctx, app.Start)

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
