package di

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	outboxengine "go-boilerplate/internal/controller/outbox"
	workerengine "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/usecase/boundary/job"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/xerrors"
)

func Test_commonOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("replay ワンショットが必要とする依存だけで結線が成立する", func(t *testing.T) {
			t.Parallel()

			var replay outboxuc.ReplayUsecase

			opts := append(commonOptions(config.Config{}),
				fx.Populate(&replay), fx.WithLogger(NewFxEventLogger))

			require.NoError(t, fx.ValidateApp(opts...))
		})

		t.Run("relay engine は共通モジュールに含まれずOutboxRelayModuleが要る", func(t *testing.T) {
			t.Parallel()

			var engine *outboxengine.Engine

			withoutRelay := append(commonOptions(config.Config{}), fx.Populate(&engine), fx.NopLogger)
			require.Error(t, fx.ValidateApp(withoutRelay...))

			withRelay := append(commonOptions(config.Config{}),
				module.OutboxRelayModule(outboxbndry.ChannelHTTP, stopgrace.New(time.Minute)), fx.Populate(&engine), fx.NopLogger)
			require.NoError(t, fx.ValidateApp(withRelay...))
		})

		t.Run("Job と Worker の実行役は共通モジュールに含まれない", func(t *testing.T) {
			t.Parallel()

			var (
				runner job.Runner
				worker *workerengine.Engine
			)

			require.ErrorContains(t,
				fx.ValidateApp(append(commonOptions(config.Config{}), fx.Populate(&runner), fx.NopLogger)...),
				"missing type: job.Runner")
			require.ErrorContains(t,
				fx.ValidateApp(append(commonOptions(config.Config{}), fx.Populate(&worker), fx.NopLogger)...),
				"missing type: *worker.Engine")
		})
	})
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func Test_commonOptions_ReleasesOnConstructionFailure(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	// RunOutboxReplay と同じく、最後の fx.Populate が解決に失敗する形にする。
	var engine *outboxengine.Engine
	app := fx.New(
		fx.Options(commonOptions(loadConfig(t))...),
		releasedOnce(t),
		fx.Populate(&engine),
		fx.NopLogger,
	)

	require.ErrorContains(t, app.Err(), "missing type: *outbox.Engine")
	require.NoError(t, app.Stop(t.Context()))
}

func Test_failClosedChan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したエラーを 1 件送信した後クローズ済みのチャンネルを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("build failed")

			ch := failClosedChan(wantErr)
			require.ErrorIs(t, <-ch, wantErr)

			_, ok := <-ch
			assert.False(t, ok)
		})
	})
}
