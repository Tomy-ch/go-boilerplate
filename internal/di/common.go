package di

import (
	"context"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"

	"go.uber.org/fx"
)

// callSkip は Named().CallerSkip() で飛ばすフレーム数。newJobFuncs / newWorkerFuncs のクロージャと
// [NewFxEventLogger] が同じ値を共有するため、いずれかの呼び出し段数を変えると見直しが必要。
const callSkip = 1

// StopFunc は、実行対象の停止関数の型を表します。
type StopFunc func(ctx context.Context) error

// commonOptions は、server を除くプロファイル（job / worker / outbox relay）が共有するモジュール群を返します。
func commonOptions(cfg config.Config) []fx.Option {
	return []fx.Option{
		lifecycle.Module(),
		module.ConfigModule(cfg),
		module.LoggingModule(),
		module.ObservabilityModule(),
		module.DatabaseModule(),
		module.SystemModule(),
		module.InfrastructureModule(),
		module.UsecaseModule(),
	}
}

// failClosedChan は、err を 1 件送信したうえでクローズ済みのチャネルを返します。
// 共有の done チャネルは lifecycle hook の goroutine が送信・クローズを所有するため、
// start が自前で失敗を返す経路では二重送信・二重クローズを避けて専用チャネルを使います。
func failClosedChan(err error) <-chan error {
	ch := make(chan error, 1)
	ch <- err
	close(ch)

	return ch
}
