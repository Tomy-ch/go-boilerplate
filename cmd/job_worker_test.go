package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

func Test_newJobCommand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りなしの固有フラグを対象ジョブに渡す", func(t *testing.T) {
			t.Parallel()
			requireJobArgs(t, []string{"outbox-gc", "--batch-size=100"}, []string{"--batch-size=100"}, 0)
		})

		t.Run("共通フラグが名前の前でも固有フラグを渡す", func(t *testing.T) {
			t.Parallel()
			requireJobArgs(t, []string{"--timeout", "30s", "outbox-gc", "--batch-size=100"}, []string{"--batch-size=100"}, 30*time.Second)
		})

		t.Run("固有フラグの後の共通フラグだけを取り除く", func(t *testing.T) {
			t.Parallel()
			input := []string{"outbox-gc", "--limit", "100", "--timeout=5s", "--dry-run", "--limit", "200"}
			expected := []string{"--limit", "100", "--dry-run", "--limit", "200"}
			requireJobArgs(t, input, expected, 5*time.Second)
		})

		t.Run("区切り後の共通フラグとヘルプをそのまま渡す", func(t *testing.T) {
			t.Parallel()
			input := []string{"outbox-gc", "--timeout=5s", "--", "--timeout=30s", "--help"}
			requireJobArgs(t, input, []string{"--timeout=30s", "--help"}, 5*time.Second)
		})

		t.Run("ジョブ名だけなら固有引数なしで起動する", func(t *testing.T) {
			t.Parallel()
			requireJobArgs(t, []string{"outbox-gc"}, nil, 0)
		})

		t.Run("ヘルプではジョブを起動しない", func(t *testing.T) {
			t.Parallel()
			cmd := newJobCommand(func(context.Context, string, []string, time.Duration) error {
				t.Fatal("ヘルプの表示でジョブを起動しました")
				return nil
			})
			output, err := executeCLICommand(t, cmd, "--help")
			require.NoError(t, err)
			assert.Contains(t, output, "--timeout")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数がなければジョブを起動しない", func(t *testing.T) {
			t.Parallel()
			cmd := newJobCommand(func(context.Context, string, []string, time.Duration) error {
				t.Fatal("ジョブ名がないままジョブを起動しました")
				return nil
			})
			_, err := executeCLICommand(t, cmd)
			require.ErrorIs(t, err, errJobNameRequired)
		})

		t.Run("固有フラグだけではジョブ名として扱わない", func(t *testing.T) {
			t.Parallel()
			cmd := newJobCommand(func(context.Context, string, []string, time.Duration) error {
				t.Fatal("ジョブ名がないままジョブを起動しました")
				return nil
			})
			_, err := executeCLICommand(t, cmd, "--batch-size=100")
			require.ErrorIs(t, err, errJobNameRequired)
		})

		t.Run("タイムアウトの値が不正なら起動しない", func(t *testing.T) {
			t.Parallel()
			cmd := newJobCommand(func(context.Context, string, []string, time.Duration) error {
				t.Fatal("不正なタイムアウトでジョブを起動しました")
				return nil
			})
			_, err := executeCLICommand(t, cmd, "outbox-gc", "--batch-size=100", "--timeout=invalid")
			require.ErrorContains(t, err, "invalid argument")
		})

		t.Run("固有フラグの検証エラーを呼び出し元へ返す", func(t *testing.T) {
			t.Parallel()
			wantErr := xerrors.New("invalid job flags")
			cmd := newJobCommand(func(_ context.Context, _ string, args []string, _ time.Duration) error {
				assert.Equal(t, []string{"--unknown", "--batch-size=1", "--batch-size=2"}, args)
				return wantErr
			})
			_, err := executeCLICommand(t, cmd, "outbox-gc", "--unknown", "--batch-size=1", "--batch-size=2")
			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_newWorkerCommand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した名前で一度だけ起動する", func(t *testing.T) {
			t.Parallel()
			calls := 0
			cmd := newWorkerCommand(func(_ context.Context, name string) error {
				calls++
				assert.Equal(t, "archive-worker", name)
				return nil
			})
			_, err := executeCLICommand(t, cmd, "archive-worker")
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
		})

		t.Run("ヘルプではワーカーを起動しない", func(t *testing.T) {
			t.Parallel()
			output, err := executeCLICommand(t, workerCommandWithoutStart(t), "--help")
			require.NoError(t, err)
			assert.Contains(t, output, "worker <worker-name>")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前を指定しなければ起動しない", func(t *testing.T) {
			t.Parallel()
			_, err := executeCLICommand(t, workerCommandWithoutStart(t))
			require.ErrorContains(t, err, "arg(s)")
		})

		t.Run("余分な位置引数を指定すると起動しない", func(t *testing.T) {
			t.Parallel()
			_, err := executeCLICommand(t, workerCommandWithoutStart(t), "archive-worker", "unused")
			require.ErrorContains(t, err, "arg(s)")
		})

		t.Run("未対応フラグを指定すると起動しない", func(t *testing.T) {
			t.Parallel()
			_, err := executeCLICommand(t, workerCommandWithoutStart(t), "archive-worker", "--unused")
			require.ErrorContains(t, err, "unknown flag")
		})

		t.Run("区切り後に余分な引数を指定しても起動しない", func(t *testing.T) {
			t.Parallel()
			_, err := executeCLICommand(t, workerCommandWithoutStart(t), "archive-worker", "--", "--unused")
			require.ErrorContains(t, err, "arg(s)")
		})
	})
}

func Test_runJobCommand(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、読み込みのエラーを包まずに返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			requireConfigLoadError(t, runJobCommand(t.Context(), "no-job", nil, 0))
		})
	})
}

func Test_runWorkerCommand(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、読み込みのエラーを包まずに返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			requireConfigLoadError(t, runWorkerCommand(t.Context(), "no-worker"))
		})
	})
}

func requireConfigLoadError(t *testing.T, err error) {
	t.Helper()

	_, want := config.SetUpConfig()
	require.ErrorIs(t, want, config.ErrFailedToParseConfig)
	require.EqualError(t, err, want.Error())
}

func restoreEnvAfterTest(t *testing.T) {
	t.Helper()

	snapshot := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, kv := range snapshot {
			k, v, _ := strings.Cut(kv, "=")
			//nolint:usetesting // テスト後の環境変数一括復元のため t.Setenv は使用できない
			_ = os.Setenv(k, v)
		}
	})
}

func requireJobArgs(t *testing.T, input, wantArgs []string, wantTimeout time.Duration) {
	t.Helper()

	calls := 0
	cmd := newJobCommand(func(_ context.Context, name string, args []string, timeout time.Duration) error {
		calls++
		assert.Equal(t, "outbox-gc", name)
		assert.Equal(t, wantArgs, append([]string(nil), args...))
		assert.Equal(t, wantTimeout, timeout)
		return nil
	})
	_, err := executeCLICommand(t, cmd, input...)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func workerCommandWithoutStart(t *testing.T) *cobra.Command {
	t.Helper()

	return newWorkerCommand(func(context.Context, string) error {
		t.Fatal("引数検証またはヘルプの段階でワーカーを起動しました")
		return nil
	})
}

func executeCLICommand(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()

	var output bytes.Buffer
	root := &cobra.Command{Use: "server", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(&output)
	root.SetErr(io.Discard)
	root.AddCommand(cmd)
	root.SetArgs(append([]string{cmd.Name()}, args...))
	err := root.ExecuteContext(t.Context())
	return output.String(), err
}
