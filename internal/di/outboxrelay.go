package di

import (
	"context"

	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// outboxRelayCommonOptions は、relay / replay が共有する共通モジュール群を返します。
func outboxRelayCommonOptions(cfg *config.Config) []fx.Option {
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

// NewOutboxRelayCore は、channel を担う relay 常駐プロセス用の fx.App を構成する fx.Option を返します。
func NewOutboxRelayCore(cfg *config.Config, channel outboxbndry.Channel) fx.Option {
	return fx.Options(append(outboxRelayCommonOptions(cfg), module.OutboxRelayModule(channel))...)
}

// NewOutboxRelayApp は、channel を担う relay 常駐プロセス用の fx.App を生成します。
// 停止軸を停止猶予へ一本化する理由は internal/di/README.md の Execution Profile Switching を参照。
func NewOutboxRelayApp(cfg *config.Config, channel outboxbndry.Channel) *fx.App {
	return fx.New(
		NewOutboxRelayCore(cfg, channel),
		fx.StopTimeout(config.NewApplicationConfig(cfg).ShutdownTimeout()),
		fx.WithLogger(NewFxEventLogger),
	)
}

// RunOutboxReplay は、dead 状態の outbox 行を pending へ戻すワンショット実行を行い、
// 書き換えた行数と発生したエラーを返します。messageID が nil の場合は全 dead 行を対象とします。
// 起動した後は、ctx がキャンセルされても停止処理を行い、そのエラーも合わせて返します。
// DI グラフの構築に失敗した場合、replay を実行せずその構築エラーを返します。
func RunOutboxReplay(ctx context.Context, cfg *config.Config, messageID *uuid.UUID) (int64, error) {
	var replay outboxuc.ReplayUsecase

	opts := append(outboxRelayCommonOptions(cfg),
		fx.Populate(&replay), fx.WithLogger(NewFxEventLogger))
	app := fx.New(opts...)

	// fx.Populate は構築失敗時に nil を残すため、replay の参照より先にエラーを返す。
	if err := app.Err(); err != nil {
		return 0, err
	}

	if err := app.Start(ctx); err != nil {
		return 0, err
	}

	result, runErr := replay.ReplayDead(ctx, messageID)

	// 停止猶予は APP_SHUTDOWN_TIMEOUT に一本化（独立した magic number を持たない）。
	stopCtx, cancel := context.WithTimeout(context.Background(), config.NewApplicationConfig(cfg).ShutdownTimeout())
	defer cancel()
	stopErr := app.Stop(stopCtx) //nolint:contextcheck // 停止用 context は意図的に ctx を継承しない

	// replay 失敗と OnStop 失敗（DB プール Close 等）の双方をオペレータへ可視化する。
	return result, xerrors.Join(runErr, stopErr)
}
