package main

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/pkg/uuid"
)

// newOutboxRelayCommand は、outbox relay コマンドを生成します（replay サブコマンドを含む）。
func newOutboxRelayCommand() *cobra.Command {
	var channel string

	cmd := &cobra.Command{
		Use:   "outbox-relay",
		Short: "outbox relay を起動します。",
		Long: "outbox-relay コマンドは、outbox テーブルを周期 poll して未 publish メッセージを送る relay を起動し、\n" +
			"SIGTERM まで常駐します。--channel で担当する配送チャネルを 1 つ選び、そのチャネルの行だけを配送します。",
		RunE: func(_ *cobra.Command, _ []string) error { return outboxRelayRun(channel) },
	}
	// 既定値なし: 誤ったチャネルでの起動は担当者不在のレーンを作り、滞留が lag の欠測になる
	// （internal/cli/outbox/README.md の --channel を参照）。
	cmd.Flags().StringVar(&channel, "channel", "", "担当する配送チャネル（http / realtime）")
	_ = cmd.MarkFlagRequired("channel")
	cmd.AddCommand(newOutboxReplayCommand(newOutboxReplayRun(di.RunOutboxReplay)))
	return cmd
}

func outboxRelayRun(channel string) error {
	ch, err := outboxbndry.ParseChannel(channel)
	if err != nil {
		return err
	}

	cfg, err := config.SetUpConfig()
	if err != nil {
		return err
	}
	grace := stopgrace.New(config.NewApplicationConfig(cfg).ShutdownTimeout())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	app := di.NewOutboxRelayApp(cfg, ch, grace)
	startApp, stopApp := di.NewApplicationServer(app)

	return outboxcli.RunRelay(ctx, grace, startApp, stopApp)
}

// newOutboxReplayCommand は、dead 行を pending へ戻す replay サブコマンドを生成します。
func newOutboxReplayCommand(replay outboxcli.ReplayFunc) *cobra.Command {
	var messageID string

	cmd := &cobra.Command{
		Use:   "replay",
		Short: "dead 状態の outbox 行を pending へ戻します。",
		Long: "replay コマンドは、dead 状態の outbox 行を pending へ戻し再 publish 対象に復帰させます。\n" +
			"--message-id 指定時は当該行のみ、未指定なら全 dead 行が対象です。空の値と位置引数は受け付けません。\n" +
			"--message-id を複数回指定した場合は、最後の値だけを使い、検査します。",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var rawMessageID *string
			if cmd.Flags().Changed("message-id") {
				rawMessageID = &messageID
			}
			count, err := outboxcli.RunReplayWith(cmd.Context(), rawMessageID, replay)
			if err != nil {
				return err
			}
			cmd.Printf("replayed %d outbox row(s)\n", count)
			return nil
		},
	}
	cmd.Flags().StringVar(&messageID, "message-id", "", "対象の message_id（未指定なら全 dead 行）")
	return cmd
}

func newOutboxReplayRun(
	replay func(ctx context.Context, cfg config.Config, messageID *uuid.UUID) (int64, error),
) outboxcli.ReplayFunc {
	return func(ctx context.Context, messageID *uuid.UUID) (int64, error) {
		cfg, err := config.SetUpConfig()
		if err != nil {
			return 0, err
		}

		ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		return replay(ctx, cfg, messageID)
	}
}
