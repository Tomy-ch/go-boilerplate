package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/internal/config"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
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
		t.Run("設定が壊れていると、読み込みのエラーを包まずに返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			requireConfigLoadError(t, outboxRelayRun("http"))
		})

		t.Run("不正なチャネルは、設定を読み込む前に弾く", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			require.ErrorIs(t, outboxRelayRun("unknown"), outboxbndry.ErrUnknownChannel)
		})
	})
}

func Test_newOutboxReplayRun(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("読み込んだ設定と message-id を渡し、件数とエラーをそのまま返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "123s")

			id := uuidtestkit.NewTestFromSalt(t, "replay-run")
			wantErr := xerrors.New("replay failed")
			run := newOutboxReplayRun(func(_ context.Context, cfg config.Config, messageID *uuid.UUID) (int64, error) {
				assert.Equal(t, 123*time.Second, config.NewApplicationConfig(cfg).ShutdownTimeout())
				assert.Equal(t, &id, messageID)
				return 3, wantErr
			})

			count, err := run(t.Context(), &id)
			require.ErrorIs(t, err, wantErr)
			assert.Equal(t, int64(3), count)
		})

		//nolint:paralleltest // 環境変数とプロセス全体のシグナルを使うため並列化不可
		t.Run("実行中の SIGTERM を、渡した context のキャンセルに変える", func(t *testing.T) {
			restoreEnvAfterTest(t)

			// コマンド側の登録が消えても、テストのプロセスごと終わらずに失敗させる。
			received := make(chan os.Signal, 1)
			signal.Notify(received, syscall.SIGTERM)
			defer signal.Stop(received)

			run := newOutboxReplayRun(func(ctx context.Context, _ config.Config, _ *uuid.UUID) (int64, error) {
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					return 0, err
				}
				timeout := time.After(10 * time.Second)
				select {
				case <-received:
				case <-timeout:
					return 0, xerrors.New("SIGTERM was not delivered")
				}

				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-timeout:
					return 0, nil
				}
			})

			_, err := run(t.Context(), nil)
			require.ErrorIs(t, err, context.Canceled)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、replay を呼ばずに読み込みのエラーを返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			calls := 0
			run := newOutboxReplayRun(func(context.Context, config.Config, *uuid.UUID) (int64, error) {
				calls++
				return 1, nil
			})

			count, err := run(t.Context(), nil)
			requireConfigLoadError(t, err)
			assert.Zero(t, count)
			assert.Zero(t, calls)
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
