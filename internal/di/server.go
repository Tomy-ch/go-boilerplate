// Package di は、依存性注入（DI）コンテナの中心的な役割を果たす機能を提供します。
package di

import (
	"context"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/module/core"
	"go-boilerplate/internal/di/server"
	"go-boilerplate/internal/di/server/hook"

	"go.uber.org/fx"
)

// NewApplicationServer は、組み立て済みの fx.App を受け取り、その起動／停止を行う lifecycle 関数（start, stop）を返します。
func NewApplicationServer(app *fx.App) (func(context.Context) error, func(context.Context) error) {
	start := func(ctx context.Context) error {
		return app.Start(ctx)
	}

	stop := func(ctx context.Context) error {
		return app.Stop(ctx)
	}

	return start, stop
}

// applicationCoreOptions は、アプリケーションコアを構成する fx.Option 群を返します。
func applicationCoreOptions(cfg *config.Config, onStartFailure hook.StartFailureNotifier) []fx.Option {
	return append(serveBaseOptions(cfg, onStartFailure), serveRealtimeOptions()...)
}

// serveRealtimeOptions は、Realtime Delivery の受信側 runtime を結線します。結線は sample-api:line の
// マーカー 1 行だけで行い、その行が落ちても関数が成り立つよう append で書きます
// （その 1 行で何が外れるかは internal/di/module/README.md「Design Policy」）。
func serveRealtimeOptions() []fx.Option {
	opts := make([]fx.Option, 0, 1)
	opts = append(opts, module.ServeRealtimeModule()) // sample-api:line

	return opts
}

// serveBaseOptions は、Realtime Delivery を含まないアプリケーションコアです。
func serveBaseOptions(cfg *config.Config, onStartFailure hook.StartFailureNotifier) []fx.Option {
	return []fx.Option{
		lifecycle.Module(),
		module.ConfigModule(cfg),
		core.ValidatorModule(),
		core.RedactionModule(),
		core.SecurityCookieModule(),
		core.AuthnModule(),
		core.BasicAuthModule(),
		core.SkipperModule(),
		module.LoggingModule(),
		module.ObservabilityModule(),
		module.DatabaseModule(),
		module.SystemModule(),
		module.InfrastructureModule(),
		module.UsecaseModule(),
		module.ServeSignInModule(),
		module.ControllerModule(),
		server.MiddlewareModule(),
		server.Module(),
		server.HookModule(onStartFailure),
	}
}

// NewApplicationCore は、アプリケーションの fx.App インスタンスを作成します。
// onStartFailure は、serve の起動の失敗の通知先です（[hook.StartFailureNotifier]）。
// extra はテスト時に依存を差し替える（fx.Replace / fx.Decorate）ための seam で、本番呼び出しでは渡しません。
func NewApplicationCore(cfg *config.Config, onStartFailure hook.StartFailureNotifier, extra ...fx.Option) *fx.App {
	opts := append(applicationCoreOptions(cfg, onStartFailure), fx.WithLogger(NewFxEventLogger))
	return fx.New(append(opts, extra...)...)
}
