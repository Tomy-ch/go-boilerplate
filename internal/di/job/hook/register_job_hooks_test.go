package hook

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"

	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	mock_shutdowner "go-boilerplate/internal/di/shutdowner/mock"
	mock_logging "go-boilerplate/internal/logging/mock"
	mock_job "go-boilerplate/internal/usecase/boundary/job/mock"
)

func TestRegisterJobHooks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("start_stopフックが登録されstartでジョブが実行される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)

			var startFn func(context.Context) error
			reg := mock_lifecycle.NewMockRegistrar(ctrl)
			sd := mock_shutdowner.NewMockShutdowner(ctrl)
			runner := mock_job.NewMockRunner(ctrl)
			logger := mock_logging.NewMockLogger(ctrl)

			dummy := func(context.Context) error { return nil }
			reg.EXPECT().RegisterStart(gomock.AssignableToTypeOf(dummy)).Do(func(args ...any) {
				fn, ok := args[0].(func(context.Context) error)
				require.True(t, ok)
				startFn = fn
			}).Times(1)
			reg.EXPECT().RegisterStop(gomock.AssignableToTypeOf(dummy)).Times(1)

			doneCh := make(chan error, 1)
			state := mock_job.NewMockState(ctrl)
			state.EXPECT().Snapshot().Return("job-x", []string{"a"}, doneCh).Times(1)
			runner.EXPECT().Run(gomock.Any(), "job-x", []string{"a"}).Return(nil).Times(1)
			sd.EXPECT().Shutdown().Return(nil).Times(1)

			osCfg := config.NewOperatingSystemConfig(config.MockConfigForTest(t))
			RegisterJobHooks(reg, sd, runner, logger, osCfg, state, stopgrace.New(time.Minute))

			require.NotNil(t, startFn)
			require.NoError(t, startFn(context.Background()))

			// goroutine の完了を done のクローズで待つ（sleep 不要・決定的）。
			require.NoError(t, <-doneCh)
			_, ok := <-doneCh
			require.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始の直前に停止を求められていれば、ジョブを開始せずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)

				var start func(context.Context) error
				reg := mock_lifecycle.NewMockRegistrar(ctrl)
				reg.EXPECT().RegisterStart(gomock.Any()).Do(func(fn func(context.Context) error) { start = fn })
				reg.EXPECT().RegisterStop(gomock.Any())
				state := mock_job.NewMockState(ctrl)
				state.EXPECT().Snapshot().Times(0)

				grace := stopgrace.New(time.Minute)
				grace.Begin()

				RegisterJobHooks(
					reg, mock_shutdowner.NewMockShutdowner(ctrl), mock_job.NewMockRunner(ctrl), mock_logging.NewMockLogger(ctrl),
					config.NewOperatingSystemConfig(config.MockConfigForTest(t)), state, grace,
				)

				require.ErrorIs(t, start(t.Context()), grace.StopRequested())
				synctest.Wait()
			})
		})
	})
}

func Test_runJobAndShutdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブが無い場合はログ出力のみで停止する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sd := mock_shutdowner.NewMockShutdowner(ctrl)
			runner := mock_job.NewMockRunner(ctrl)
			logger := mock_logging.NewMockLogger(ctrl)
			named := mock_logging.NewMockLogger(ctrl)

			state := mock_job.NewMockState(ctrl)
			state.EXPECT().Snapshot().Return("", []string{}, nil).Times(1)
			logger.EXPECT().Named("job.Hooks").Return(named).Times(1)
			named.EXPECT().Info(gomock.Any(), "No job to run", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
			sd.EXPECT().Shutdown().Return(nil).Times(1)
			runner.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			osCfg := config.NewOperatingSystemConfig(config.MockConfigForTest(t))
			runJobAndShutdown(context.Background(), sd, runner, logger, osCfg, state)
		})

		t.Run("ジョブがある場合はrunnerが実行されdoneに結果が送られる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sd := mock_shutdowner.NewMockShutdowner(ctrl)
			runner := mock_job.NewMockRunner(ctrl)
			logger := mock_logging.NewMockLogger(ctrl)

			doneCh := make(chan error, 1)
			state := mock_job.NewMockState(ctrl)
			state.EXPECT().Snapshot().Return("job-x", []string{"a", "b"}, doneCh).Times(1)
			runner.EXPECT().Run(gomock.Any(), "job-x", []string{"a", "b"}).Return(nil).Times(1)
			sd.EXPECT().Shutdown().Return(nil).Times(1)

			osCfg := config.NewOperatingSystemConfig(config.MockConfigForTest(t))
			runJobAndShutdown(context.Background(), sd, runner, logger, osCfg, state)

			require.NoError(t, <-doneCh)
			_, ok := <-doneCh
			require.False(t, ok)
		})
	})
}

func Test_shutdown(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Shutdown失敗時はエラーログが出力される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sd := mock_shutdowner.NewMockShutdowner(ctrl)
			logger := mock_logging.NewMockLogger(ctrl)
			named := mock_logging.NewMockLogger(ctrl)

			sd.EXPECT().Shutdown().Return(assert.AnError).Times(1)
			logger.EXPECT().Named("job.Hooks").Return(named).Times(1)
			named.EXPECT().Error(gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

			shutdown(context.Background(), sd, logger)
		})
	})
}
