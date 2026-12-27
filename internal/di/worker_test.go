package di

import (
	"context"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/cli/stopgrace"
	cliworker "go-boilerplate/internal/cli/worker"
	config "go-boilerplate/internal/config"
	workerengine "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/di/lifecycle"
	diworker "go-boilerplate/internal/di/worker"
	"go-boilerplate/internal/di/worker/hook"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/pkg/xerrors"
)

func TestNewWorkerCore(t *testing.T) {
	t.Parallel()

	require.NoError(t, fx.ValidateApp(NewWorkerCore(&config.Config{}, stopgrace.New(time.Minute)), fx.WithLogger(NewFxEventLogger)))
}

func TestNewWorkerCore_BootsWithMockedDB(t *testing.T) {
	// worker 未選択(state 未設定)でも起動・停止でき、health listener の起動/停止まで通ることを確認する。
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
	// health listener のポート衝突を避けるため OS 割り当ての空きポートを使う。
	t.Setenv("WORKER_HEALTH_LISTEN_ADDR", "127.0.0.1:0")

	ctrl := gomock.NewController(t)
	mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
	mockDB.EXPECT().Close().Return(nil).AnyTimes()
	mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
	mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

	app := fx.New(
		NewWorkerCore(loadConfig(t), stopgrace.New(time.Minute)),
		fx.Replace(fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver)))),
		fx.NopLogger,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, app.Start(ctx))

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopCancel()
	require.NoError(t, app.Stop(stopCtx))
}

func TestNewWorkerCore_ClosesDBOnceWhenHealthPortIsOccupied(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
	t.Setenv("WORKER_HEALTH_LISTEN_ADDR", ":"+strconv.Itoa(occupiedPort(t)))

	mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	mockDB.EXPECT().Close().Return(nil).Times(1)
	mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
	mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

	app := fx.New(
		NewWorkerCore(loadConfig(t), stopgrace.New(time.Minute)),
		fx.Replace(fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver)))),
		fx.NopLogger,
	)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.ErrorIs(t, app.Start(ctx), syscall.EADDRINUSE)
	require.NoError(t, app.Stop(ctx))
}

func TestNewWorkerCore_RejectsNonPositiveDrainTimeout(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
	t.Setenv("WORKER_DRAIN_TIMEOUT", "0s")

	mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))

	app := fx.New(
		NewWorkerCore(loadConfig(t), stopgrace.New(time.Minute)),
		fx.Replace(fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver)))),
		fx.NopLogger,
	)

	require.ErrorIs(t, app.Err(), diworker.ErrInvalidShutdownGrace)
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func TestRunWorker(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("stop: start していない状態で stop を呼ぶとエラーなしで成功する", func(t *testing.T) {
			_, stop := RunWorker(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, stop)

			require.NoError(t, stop(context.Background()))
		})

		//nolint:paralleltest // t.Setenv を使用するため並列化不可
		t.Run("start: 正常に起動すると done を返し stop で正常終了する", func(t *testing.T) {
			// health listener のポート衝突を避けるため OS 割り当ての空きポートを使う。
			t.Setenv("WORKER_HEALTH_LISTEN_ADDR", "127.0.0.1:0")

			start, stop := RunWorker(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			done := start(context.Background(), "no-worker")
			require.NotNil(t, done)
			// no-worker は未登録のため engine が即座にエラーを done へ返す（起動自体は成功）。
			require.ErrorIs(t, <-done, workerengine.ErrUnknownWorker)

			require.NoError(t, stop(context.Background()))
		})

		//nolint:paralleltest // t.Setenv を使用するため並列化不可
		t.Run("start: 渡した猶予がすでに始まっていれば、engine を起動せずに nil を返す", func(t *testing.T) {
			t.Setenv("WORKER_HEALTH_LISTEN_ADDR", "127.0.0.1:0")

			grace := stopgrace.New(time.Minute)
			start, _ := RunWorker(loadConfig(t), grace)
			grace.Begin()

			require.NoError(t, <-start(context.Background(), "no-worker"))
		})
	})

	//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
	t.Run("異常系", func(t *testing.T) {
		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: キャンセル済みコンテキストで開始すると context.Canceled を返してチャンネルを閉じる", func(t *testing.T) {
			start, stop := RunWorker(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			done := start(ctx, "no-worker")
			err := <-done
			require.ErrorIs(t, err, context.Canceled)

			_, ok := <-done
			require.False(t, ok)

			require.NoError(t, stop(context.Background()))
		})

		//nolint:paralleltest // t.Setenv を使用するため並列化不可
		t.Run("start: ヘルス用のポートが使用中だと起動の失敗を返してチャンネルを閉じ、続く stop は成功する", func(t *testing.T) {
			t.Setenv("WORKER_HEALTH_LISTEN_ADDR", ":"+strconv.Itoa(occupiedPort(t)))

			start, stop := RunWorker(loadConfig(t), stopgrace.New(time.Minute))

			done := start(context.Background(), "no-worker")
			require.ErrorIs(t, <-done, syscall.EADDRINUSE)

			_, ok := <-done
			assert.False(t, ok)

			require.NoError(t, stop(context.Background()))
		})

		//nolint:paralleltest // t.Setenv を使用するため並列化不可
		t.Run("stop: 起動後にキャンセル済み context で停止すると context.Canceled を返す", func(t *testing.T) {
			t.Setenv("WORKER_HEALTH_LISTEN_ADDR", "127.0.0.1:0")

			start, stop := RunWorker(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			done := start(context.Background(), "no-worker")
			require.ErrorIs(t, <-done, workerengine.ErrUnknownWorker)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			require.ErrorIs(t, stop(ctx), context.Canceled)
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: fx グラフの構築に失敗すると panic せず構築エラーを閉じ済みチャンネルで返す", func(t *testing.T) {
			start, stop := RunWorker(brokenLoggerConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			// nil 参照の退行が起きても panic をこのテスト内で捕捉し、同一パッケージの後続テストを巻き込まない。
			var done <-chan error
			require.NotPanics(t, func() {
				done = start(context.Background(), "no-worker")
			})

			require.ErrorContains(t, <-done, "invalid APP_LOG_LEVEL")

			_, ok := <-done
			assert.False(t, ok)
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("stop: fx グラフの構築に失敗すると panic せず構築エラーを返す", func(t *testing.T) {
			_, stop := RunWorker(brokenLoggerConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, stop)

			// nil 参照の退行が起きても panic をこのテスト内で捕捉し、同一パッケージの後続テストを巻き込まない。
			var err error
			require.NotPanics(t, func() {
				err = stop(context.Background())
			})

			require.ErrorContains(t, err, "invalid APP_LOG_LEVEL")
		})
	})
}

func Test_newWorkerFuncs(t *testing.T) {
	t.Parallel()

	const grace = 65 * time.Second

	occupied := ":" + strconv.Itoa(occupiedPort(t))

	// newRun は、本物の Fx と worker の起動フックをつなぎ、worker コマンドと同じ流れで動かす関数を返します。
	// begin は起動フックの前に、closeDependency と closeLast はこの順に停止で呼ばれます。
	newRun := func(
		t *testing.T, addr string, begin func(), closeDependency func(context.Context) error, closeLast func(),
	) func(context.Context) error {
		t.Helper()

		log := logging.NewTestLogger(t)
		cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Worker.HealthListenAddr = addr })
		engine, err := workerengine.New(
			nil, workerengine.Settings{}, observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), log,
		)
		require.NoError(t, err)

		state, stopGrace := workerengine.NewState(), stopgrace.New(grace)
		app := fx.New(
			fx.NopLogger,
			fx.Invoke(func(lc fx.Lifecycle) {
				lc.Append(fx.StopHook(closeLast))
				lc.Append(fx.StopHook(closeDependency))
				lc.Append(fx.StartHook(begin))
				hook.RegisterWorkerHooks(
					lifecycle.NewLifecycleRegistrar(lc), engine, state, config.NewWorkerConfig(cfg), log, stopGrace,
				)
			}),
		)

		return func(ctx context.Context) error {
			return cliworker.RunWorkerWith(ctx, "w", stopGrace, func() (cliworker.StartFunc, cliworker.StopFunc) {
				start, stop := newWorkerFuncs(app, stopGrace, state, log)

				return start, cliworker.StopFunc(stop)
			})
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の途中のシグナルでは、engine を起動せずに停止フックをすべて終えて nil を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				var calls []string

				require.NoError(t, newRun(t, "127.0.0.1:0",
					func() { signal(); synctest.Wait() },
					func(ctx context.Context) error { calls = append(calls, "dependency"); return ctx.Err() },
					func() { calls = append(calls, "last") },
				)(ctx))
				assert.Equal(t, []string{"dependency", "last"}, calls)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動に失敗した後の片付けの途中でシグナルが来ても、残りの停止フックを 1 回ずつ呼び、起動の失敗だけを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				var calls []string

				err := newRun(t, occupied, func() {},
					func(ctx context.Context) error {
						calls = append(calls, "dependency")
						signal()
						synctest.Wait()

						return ctx.Err()
					},
					func() { calls = append(calls, "last") },
				)(ctx)

				require.ErrorIs(t, err, syscall.EADDRINUSE)
				require.NotErrorIs(t, err, context.Canceled)
				assert.Equal(t, []string{"dependency", "last"}, calls)
			})
		})

		t.Run("片付けが詰まれば、失敗から猶予 1 回分で打ち切り、起動の失敗と期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				closes := make(chan struct{}, 2)
				began := time.Now()

				err := newRun(t, occupied, func() { time.Sleep(10 * time.Second) },
					func(context.Context) error { closes <- struct{}{}; <-release; return nil },
					func() {},
				)(t.Context())
				elapsed := time.Since(began)
				close(release)
				synctest.Wait()

				require.ErrorIs(t, err, syscall.EADDRINUSE)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, 10*time.Second+grace, elapsed)
				assert.Len(t, closes, 1)
			})
		})

		t.Run("期限が来ても起動が戻らなければ期限切れを返し、続く stop は停止フックを呼ばない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				var stops atomic.Int32
				app := fx.New(
					fx.NopLogger,
					fx.Invoke(func(lc fx.Lifecycle) {
						lc.Append(fx.StartStopHook(func() {}, func() { stops.Add(1) }))
						lc.Append(fx.StartHook(func() { <-release }))
					}),
				)
				stopGrace := stopgrace.New(grace)
				start, stop := newWorkerFuncs(app, stopGrace, workerengine.NewState(), logging.NewTestLogger(t))
				stopGrace.Begin()

				require.ErrorIs(t, <-start(t.Context(), "w"), context.DeadlineExceeded)
				require.NoError(t, stop(t.Context()))
				assert.Zero(t, stops.Load())
			})
		})

		t.Run("シグナルの後に起動が失敗しても、シグナルから数えた期限で打ち切る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				began := time.Now()

				err := newRun(t, occupied,
					func() { signal(); time.Sleep(10 * time.Second) },
					func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
					func() {},
				)(ctx)

				require.ErrorIs(t, err, syscall.EADDRINUSE)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, grace, time.Since(began))
			})
		})

		t.Run("片付けの失敗は、起動の失敗とまとめて返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				closeErr := xerrors.New("close failed")

				err := newRun(t, occupied, func() {}, func(context.Context) error { return closeErr }, func() {})(t.Context())

				require.ErrorIs(t, err, syscall.EADDRINUSE)
				require.ErrorIs(t, err, closeErr)
			})
		})
	})
}
