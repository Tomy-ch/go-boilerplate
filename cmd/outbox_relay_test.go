package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

func Test_newOutboxRelayCommand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("replay をサブコマンドとして呼び出せる", func(t *testing.T) {
			t.Parallel()
			output, err := executeCLICommand(t, newOutboxRelayCommand(), "replay", "--help")
			require.NoError(t, err)
			assert.Contains(t, output, "outbox-relay replay")
			assert.Contains(t, output, "--message-id")
		})
	})
}

func Test_newOutboxReplayCommand(t *testing.T) {
	t.Parallel()

	id := uuidtestkit.NewTestFromSalt(t, "replay-target")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数がなければ全 dead 行を対象に一度だけ実行し、件数を表示する", func(t *testing.T) {
			t.Parallel()
			output := requireReplayTarget(t, nil, 3)
			assert.Contains(t, output, "replayed 3 outbox row(s)")
		})

		t.Run("message-id を指定すると、その行だけを対象にする", func(t *testing.T) {
			t.Parallel()
			output := requireReplayTarget(t, &id, 1, "--message-id="+id.String())
			assert.Contains(t, output, "replayed 1 outbox row(s)")
		})

		t.Run("message-id を二つ指定すると、後の行だけを対象にする", func(t *testing.T) {
			t.Parallel()
			other := uuidtestkit.NewTestFromSalt(t, "replay-overridden")
			requireReplayTarget(t, &id, 1, "--message-id="+other.String(), "--message-id="+id.String())
		})

		t.Run("空の message-id の後に ID を指定すると、その行だけを対象にする", func(t *testing.T) {
			t.Parallel()
			requireReplayTarget(t, &id, 1, "--message-id=", "--message-id", id.String())
		})

		t.Run("形式が不正な message-id の後に ID を指定すると、その行だけを対象にする", func(t *testing.T) {
			t.Parallel()
			requireReplayTarget(t, &id, 1, "--message-id=not-a-uuid", "--message-id="+id.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ID を位置引数で渡すと実行しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, executeReplayWithoutRun(t, id.String()), "unknown command")
		})

		t.Run("正しい message-id に余分な位置引数が付くと実行しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, executeReplayWithoutRun(t, "--message-id="+id.String(), "unused"), "unknown command")
		})

		t.Run("等号の後が空の message-id では実行しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, executeReplayWithoutRun(t, "--message-id="), outboxcli.ErrEmptyMessageID)
		})

		t.Run("空の引数を渡した message-id では実行しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, executeReplayWithoutRun(t, "--message-id", ""), outboxcli.ErrEmptyMessageID)
		})

		t.Run("ID の後に空の message-id を指定すると実行しない", func(t *testing.T) {
			t.Parallel()
			err := executeReplayWithoutRun(t, "--message-id="+id.String(), "--message-id=")
			require.ErrorIs(t, err, outboxcli.ErrEmptyMessageID)
		})

		t.Run("形式が不正な message-id では実行しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, executeReplayWithoutRun(t, "--message-id=not-a-uuid"), "invalid UUID")
		})

		t.Run("実行の失敗を呼び出し元へ返す", func(t *testing.T) {
			t.Parallel()
			wantErr := xerrors.New("replay failed")
			cmd := newOutboxReplayCommand(func(context.Context, *uuid.UUID) (int64, error) { return 0, wantErr })
			_, err := executeCLICommand(t, cmd)
			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_outboxRelayRun(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、DI を組み立てる前に読み込みのエラーを返す", func(t *testing.T) {
			breakConfig(t)
			require.ErrorIs(t, outboxRelayRun("http"), config.ErrFailedToParseConfig)
		})

		t.Run("不正なチャネルは、設定を読み込む前に弾く", func(t *testing.T) {
			breakConfig(t)
			err := outboxRelayRun("unknown")
			require.Error(t, err)
			require.NotErrorIs(t, err, config.ErrFailedToParseConfig)
		})
	})
}

func Test_outboxReplayRun(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、DI を組み立てる前に読み込みのエラーを返す", func(t *testing.T) {
			breakConfig(t)
			count, err := outboxReplayRun(t.Context(), nil)
			require.ErrorIs(t, err, config.ErrFailedToParseConfig)
			assert.Zero(t, count)
		})
	})
}

func requireReplayTarget(t *testing.T, want *uuid.UUID, count int64, args ...string) string {
	t.Helper()

	calls := 0
	cmd := newOutboxReplayCommand(func(_ context.Context, messageID *uuid.UUID) (int64, error) {
		calls++
		assert.Equal(t, want, messageID)
		return count, nil
	})
	output, err := executeCLICommand(t, cmd, args...)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	return output
}

func executeReplayWithoutRun(t *testing.T, args ...string) error {
	t.Helper()

	cmd := newOutboxReplayCommand(func(context.Context, *uuid.UUID) (int64, error) {
		t.Fatal("引数の検証の段階で再投入を実行しました")
		return 0, nil
	})
	_, err := executeCLICommand(t, cmd, args...)
	return err
}
