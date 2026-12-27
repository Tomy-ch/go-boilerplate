package di

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/outboxrelay/hook"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

var (
	// errReplayNotRun は、書き換えを始めずに replay を終えたことを表します。
	errReplayNotRun = xerrors.New("outbox replay did not run; no rows were changed")
	// errReplayOutcomeUnknown は、書き換えの取り消しを求めた後、反映されたかを確かめられなかったことを表します。
	errReplayOutcomeUnknown = xerrors.New(
		"outbox replay was interrupted; the update may or may not have been applied, so check the dead rows before running it again",
	)
)

// outboxRelayCommonOptions は、relay / replay が共有する共通モジュール群を返します。
func outboxRelayCommonOptions(cfg config.Config) []fx.Option {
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
// grace は、プロセスの停止の猶予です（[hook.StopGrace]）。
func NewOutboxRelayCore(cfg config.Config, channel outboxbndry.Channel, grace hook.StopGrace) fx.Option {
	return fx.Options(append(outboxRelayCommonOptions(cfg), module.OutboxRelayModule(channel, grace))...)
}

// NewOutboxRelayApp は、channel を担う relay 常駐プロセス用の fx.App を生成します。
// 停止軸を停止猶予へ一本化する理由は internal/di/README.md の Execution Profile Switching を参照。
// grace は、プロセスの停止の猶予です（[hook.StopGrace]）。
func NewOutboxRelayApp(cfg config.Config, channel outboxbndry.Channel, grace hook.StopGrace) *fx.App {
	return fx.New(
		NewOutboxRelayCore(cfg, channel, grace),
		fx.StopTimeout(config.NewApplicationConfig(cfg).ShutdownTimeout()),
		fx.WithLogger(NewFxEventLogger),
	)
}

// RunOutboxReplay は、dead 状態の outbox 行を pending へ戻すワンショット実行を行い、
// 書き換えた行数と発生したエラーを返します。messageID が nil の場合は全 dead 行を対象とします。
// ctx がキャンセルされると、始めていない書き換えは行わずにエラーを返し、途中の書き換えは取り消しを試みます。
// 取り消しが間に合わず書き換えが成功したときは、キャンセルを理由にエラーを返しません。
// 起動した後は、どの場合も停止処理を行い、そのエラーも合わせて返します。停止の猶予は、キャンセルか書き換えの終わりの早いほうから数えます。
// DI グラフの構築に失敗した場合、replay を実行せずその構築エラーを返します。
func RunOutboxReplay(ctx context.Context, cfg config.Config, messageID *uuid.UUID) (int64, error) {
	var replay outboxuc.ReplayUsecase

	opts := append(outboxRelayCommonOptions(cfg),
		fx.Populate(&replay), fx.WithLogger(NewFxEventLogger))
	app := fx.New(opts...)

	// fx.Populate は構築失敗時に nil を残すため、replay の参照より先にエラーを返す。
	if err := app.Err(); err != nil {
		return 0, err
	}

	return runReplayApp(ctx, app, stopgrace.New(config.NewApplicationConfig(cfg).ShutdownTimeout()), replay, messageID)
}

// runReplayApp は、構築済みの app を起動して replay を 1 回実行し、[RunOutboxReplay] の契約で停止します。
func runReplayApp(
	ctx context.Context, app *fx.App, grace *stopgrace.Grace, replay outboxuc.ReplayUsecase, messageID *uuid.UUID,
) (int64, error) {
	// 取り消しにかかった時間のぶん停止の期限が延びないよう、キャンセルの時点で猶予を始める。
	unwatch := context.AfterFunc(ctx, func() { grace.Begin() })
	defer unwatch()

	if started, err := grace.Start(ctx, app.Start); !started {
		return 0, xerrors.Join(errReplayNotRun, err)
	}

	count, runErr := replayUnlessCanceled(ctx, replay, messageID)

	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), grace.Begin())
	defer cancel()

	stopErr := app.Stop(stopCtx)
	if stopErr != nil && runErr == nil {
		stopErr = xerrors.Wrap(stopErr, fmt.Sprintf("replayed %d outbox row(s), but cleanup failed", count))
	}

	// replay 失敗と OnStop 失敗（DB プール Close 等）の双方をオペレータへ可視化する。
	return count, xerrors.Join(runErr, stopErr)
}

// replayUnlessCanceled は、ctx がキャンセルされていなければ replay を実行します。
// キャンセルされた後の失敗には、書き換えを始めていないのか、反映を確かめられないのかを加えます。
func replayUnlessCanceled(ctx context.Context, replay outboxuc.ReplayUsecase, messageID *uuid.UUID) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, xerrors.Join(errReplayNotRun, err)
	}

	count, err := replay.ReplayDead(ctx, messageID)
	// 通信の失敗と重なると、キャンセルが err の連鎖に現れないことがある。
	if err != nil && ctx.Err() != nil {
		return count, xerrors.Join(errReplayOutcomeUnknown, err)
	}

	return count, err
}
