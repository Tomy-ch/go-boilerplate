package di

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	clijob "go-boilerplate/internal/cli/job"
	"go-boilerplate/internal/cli/stopgrace"
	config "go-boilerplate/internal/config"
	controllerjob "go-boilerplate/internal/controller/job"
	"go-boilerplate/internal/di/job/hook"
	"go-boilerplate/internal/di/lifecycle"
	mock_shutdowner "go-boilerplate/internal/di/shutdowner/mock"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/system_cqrs/idempotency"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	"go-boilerplate/internal/usecase/boundary/job"
	mock_job "go-boilerplate/internal/usecase/boundary/job/mock"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"
)

func TestNewJobCore(t *testing.T) {
	t.Parallel()

	// 本番と同じ fx.WithLogger(NewFxEventLogger) を渡し、ロガー構成子の依存解決も併せて検証する。
	require.NoError(t, fx.ValidateApp(NewJobCore(config.Config{}, stopgrace.New(time.Minute)), fx.WithLogger(NewFxEventLogger)))
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func TestNewJobCore_BootsWithMockedDB(t *testing.T) {
	// DB ドライバを IF レベルでモックに差し替えて実 Ping を回避する（ジョブは HTTP サーバを起動しないためポート上書きは不要）。
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	ctrl := gomock.NewController(t)
	mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
	mockDB.EXPECT().Close().Return(nil).AnyTimes()
	mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
	mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

	app := fx.New(
		NewJobCore(loadConfig(t), stopgrace.New(time.Minute)),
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

func TestNewJobCore_RunsIdempotencyGC(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	const scope = "job-core-test"
	ctx := t.Context()
	testCfg := loadConfig(t)
	// 掃除は scope を限らずに消すので、差し替えが効かない接続は、共有の DB へ届かずに失敗させる。
	t.Setenv("DB_NAME", "job_core_test_unreachable")
	appCfg := loadConfig(t)
	schema := testkit.NewIsolatedSchema(t, "idempotency_keys")
	reader := schema.Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	store := idempotency.New(reader, observability.NewNoopTracerFactory(t))
	txm := driver.NewTransactionManager(
		reader, config.NewDatabaseConfig(testCfg), logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t),
	)
	claim := func(key string, expiresAt time.Time) {
		require.NoError(t, txm.Do(ctx, func(ctx context.Context) error {
			claimed, err := store.Claim(ctx, idempotencybndry.ClaimParams{
				Scope: scope, Key: key, Method: "POST", Path: "/test", Fingerprint: []byte(key), ExpiresAt: expiresAt,
			})
			require.True(t, claimed)
			return err
		}))
	}
	now := time.Now()
	claim("expired-claimed", now.Add(-time.Hour))
	claim("expired-completed", now.Add(-time.Hour))
	claim("alive", now.Add(time.Hour))
	require.NoError(t, store.Complete(ctx, idempotencybndry.CompleteParams{
		Scope: scope, Key: "expired-completed", ResponseStatus: 201, ResponsePayload: []byte("{}"),
	}))

	var deletes atomic.Int32
	isolated := schema.Open(t, logging.NewTestLogger(t), func(r testkit.StatementRecord) {
		if r.Name == "DeleteExpiredIdempotencyKeys" {
			deletes.Add(1)
		}
	})
	grace := stopgrace.New(10 * time.Second)
	var (
		injected driver.DatabaseDriver
		state    job.State
		logger   logging.Logger
		osCfg    config.OperatingSystemConfig
	)
	app := fx.New(
		NewJobCore(appCfg, grace),
		fx.Replace(fx.Annotate(isolated, fx.As(new(driver.DatabaseDriver)))),
		fx.Populate(&injected, &state, &logger, &osCfg),
		fx.NopLogger,
	)
	require.NoError(t, app.Err())
	require.Same(t, isolated, injected)

	start, stop := newJobFuncs(app, grace, state, logger, osCfg)
	runCtx, cancelRun := context.WithTimeout(ctx, 30*time.Second)
	defer cancelRun()
	done := start(runCtx, "idempotency-gc", []string{"--batch-size=1"})
	var jobErr error
	select {
	case jobErr = <-done:
	case <-runCtx.Done():
		jobErr = runCtx.Err()
	}
	stopCtx, cancelStop := context.WithTimeout(ctx, 10*time.Second)
	defer cancelStop()
	require.NoError(t, stop(stopCtx))
	require.NoError(t, jobErr)

	assert.Equal(t, int32(3), deletes.Load())
	for key, remains := range map[string]bool{"expired-claimed": false, "expired-completed": false, "alive": true} {
		record, err := store.Get(ctx, scope, key)
		require.NoError(t, err)
		assert.Equal(t, remains, record != nil, key)
	}
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func TestNewJobCore_ReleasesOnConstructionFailure(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	errBuild := xerrors.New("build failed")
	app := fx.New(
		NewJobCore(loadConfig(t), stopgrace.New(time.Minute)),
		releasedOnce(t),
		fx.Invoke(func() error { return errBuild }),
		fx.NopLogger,
	)

	require.ErrorIs(t, app.Err(), errBuild)
	require.NoError(t, app.Stop(t.Context()))
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func TestRunJob(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("stop: start していない状態で stop を呼ぶとエラーなしで成功することを期待する", func(t *testing.T) {
			_, stop := RunJob(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, stop)

			err := stop(context.Background())
			require.NoError(t, err)
		})
	})

	//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
	t.Run("異常系", func(t *testing.T) {
		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: キャンセル済みコンテキストで開始すると start は context.Canceled を返してチャンネルを閉じることを期待する", func(t *testing.T) {
			start, stop := RunJob(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			done := start(ctx, "no-job", []string{})
			// start は err を送ってチャンネルを閉じる
			err := <-done
			require.Error(t, err)
			require.ErrorIs(t, err, context.Canceled)

			// チャンネルが閉じられていることを検証
			_, ok := <-done
			assert.False(t, ok)

			_ = stop(context.Background())
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: 渡した猶予が始まっていれば、ジョブを開始せずに context.Canceled を返す", func(t *testing.T) {
			grace := stopgrace.New(time.Minute)
			start, stop := RunJob(loadConfig(t), grace)
			grace.Begin()
			t.Cleanup(func() { _ = stop(context.Background()) })

			require.ErrorIs(t, <-start(context.Background(), "no-such-job", nil), context.Canceled)
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: 存在しないジョブ名で start すると runner の unknown job エラーが done チャンネルに流れることを期待する", func(t *testing.T) {
			start, stop := RunJob(loadConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			// app.Start が完了できるように background コンテキストを使用
			done := start(context.Background(), "no-such-job", []string{})

			err := <-done
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unknown job")
			assert.Contains(t, err.Error(), "no-such-job")

			// チャンネルが閉じられていることを検証
			_, ok := <-done
			assert.False(t, ok)

			_ = stop(context.Background())
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("start: fx グラフの構築に失敗すると panic せず構築エラーを閉じ済みチャンネルで返すことを期待する", func(t *testing.T) {
			start, stop := RunJob(brokenLoggerConfig(t), stopgrace.New(time.Minute))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			// nil 参照の退行が起きても panic をこのテスト内で捕捉し、同一パッケージの後続テストを巻き込まない。
			var done <-chan error
			require.NotPanics(t, func() {
				done = start(context.Background(), "no-job", []string{})
			})

			require.ErrorContains(t, <-done, "invalid APP_LOG_LEVEL")

			_, ok := <-done
			assert.False(t, ok)
		})

		//nolint:paralleltest // 親が EnsureRepoRootAndEnv(t.Setenv/t.Chdir) を使用するため並列化不可
		t.Run("stop: fx グラフの構築に失敗すると panic せず構築エラーを返すことを期待する", func(t *testing.T) {
			_, stop := RunJob(brokenLoggerConfig(t), stopgrace.New(time.Minute))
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

func Test_newJobFuncs(t *testing.T) {
	t.Parallel()

	const (
		grace   = 65 * time.Second
		startup = 10 * time.Second
	)

	idle := func() {}

	// newRun は、本物の Fx とジョブの起動フックをつなぎ、job コマンドと同じ流れで動かす関数を返します。
	// before と after は起動フックの前と後に、closeDependency は停止で呼ばれます。
	newRun := func(
		t *testing.T, before, after func(), execute, closeDependency func(context.Context) error,
	) func(context.Context) error {
		t.Helper()

		ctrl := gomock.NewController(t)
		sd := mock_shutdowner.NewMockShutdowner(ctrl)
		sd.EXPECT().Shutdown().Return(nil).AnyTimes()
		runner := mock_job.NewMockRunner(ctrl)
		runner.EXPECT().Run(gomock.Any(), "j", gomock.Any()).
			DoAndReturn(func(ctx context.Context, _ string, _ []string) error { return execute(ctx) }).AnyTimes()

		log, osCfg := logging.NewTestLogger(t), config.NewOperatingSystemConfig(config.MockConfigForTest(t))
		state, stopGrace := controllerjob.NewState(), stopgrace.New(grace)
		app := fx.New(
			fx.NopLogger,
			fx.Invoke(func(lc fx.Lifecycle) {
				lc.Append(fx.StopHook(closeDependency))
				lc.Append(fx.StartHook(before))
				hook.RegisterJobHooks(lifecycle.NewLifecycleRegistrar(lc), sd, runner, log, osCfg, state, stopGrace)
				lc.Append(fx.StartHook(after))
			}),
		)

		return func(ctx context.Context) error {
			return clijob.RunJobWith(ctx, "j", nil, 0, stopGrace, func() (clijob.StartFunc, clijob.StopFunc) {
				start, stop := newJobFuncs(app, stopGrace, state, log, osCfg)

				return clijob.StartFunc(start), clijob.StopFunc(stop)
			})
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動が戻る前に終わったジョブの結果を返し、停止フックを 1 回だけ呼ぶ", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				closes := 0
				run := newRun(t, idle, synctest.Wait,
					func(context.Context) error { return nil },
					func(ctx context.Context) error { closes++; return ctx.Err() },
				)

				require.NoError(t, run(t.Context()))
				assert.Equal(t, 1, closes)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始の直前までのシグナルでは、ジョブを開始せずに停止フックを終え、context.Canceled を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				executed, closes := false, 0
				run := newRun(t, signal, idle,
					func(context.Context) error { executed = true; return nil },
					func(ctx context.Context) error { closes++; return ctx.Err() },
				)

				require.ErrorIs(t, run(ctx), context.Canceled)
				synctest.Wait()
				assert.False(t, executed)
				assert.Equal(t, 1, closes)
			})
		})

		t.Run("開始の後、起動が戻る前のシグナルでは、ジョブを中断し、停止にはシグナルから数えた残りの猶予を渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				errInterrupted := xerrors.New("job interrupted")
				interrupted := make(chan error, 1)

				var remaining time.Duration
				run := newRun(t, idle, func() { signal(); time.Sleep(startup) },
					func(ctx context.Context) error { <-ctx.Done(); interrupted <- errInterrupted; return errInterrupted },
					func(ctx context.Context) error {
						deadline, _ := ctx.Deadline()
						remaining = time.Until(deadline)

						return nil
					},
				)

				require.ErrorIs(t, run(ctx), context.Canceled)
				require.ErrorIs(t, <-interrupted, errInterrupted)
				assert.Equal(t, grace-startup, remaining)
			})
		})

		t.Run("起動をやめた後の片付けの失敗を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closeErr := xerrors.New("close failed")
				run := newRun(t, signal, idle,
					func(context.Context) error { return nil },
					func(context.Context) error { return closeErr },
				)

				require.ErrorIs(t, run(ctx), closeErr)
			})
		})

		t.Run("起動をやめた後の片付けが詰まれば、シグナルから数えた猶予で打ち切る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				began := time.Now()
				run := newRun(t, func() { signal(); time.Sleep(startup) }, idle,
					func(context.Context) error { return nil },
					func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
				)

				require.ErrorIs(t, run(ctx), context.DeadlineExceeded)
				assert.Equal(t, grace, time.Since(began))
			})
		})

		t.Run("起動後に終わった context で停止すると、その理由を返す", func(t *testing.T) {
			t.Parallel()

			app := fx.New(fx.NopLogger, fx.Invoke(func(lc fx.Lifecycle) { lc.Append(fx.StopHook(func() {})) }))
			start, stop := newJobFuncs(
				app, stopgrace.New(grace), controllerjob.NewState(), logging.NewTestLogger(t),
				config.NewOperatingSystemConfig(config.MockConfigForTest(t)),
			)
			start(t.Context(), "j", nil)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.ErrorIs(t, stop(ctx), context.Canceled)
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
				start, stop := newJobFuncs(
					app, stopGrace, controllerjob.NewState(), logging.NewTestLogger(t),
					config.NewOperatingSystemConfig(config.MockConfigForTest(t)),
				)
				stopGrace.Begin()

				require.ErrorIs(t, <-start(t.Context(), "j", nil), context.DeadlineExceeded)
				require.NoError(t, stop(t.Context()))
				assert.Zero(t, stops.Load())
			})
		})
	})
}

func Test_jobEventFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("イベント種別とタイムゾーンを引数の値で付与する", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLogger(t)
			logger.Info(context.Background(), "job event",
				jobEventFields(logging.EventTypeStart, "Asia/Tokyo")...)

			require.Equal(t, 1, logs.Len())
			fields := logs.All()[0].ContextMap()
			assert.Equal(t, logging.EventTypeStart, fields[logging.EventTypeKey])
			assert.Equal(t, "Asia/Tokyo", fields[logging.EventTzKey])
		})

		t.Run("発生時刻に呼び出し時点の現在時刻を付与する", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLogger(t)

			before := time.Now()
			fields := jobEventFields(logging.EventTypeEnd, "UTC")
			after := time.Now()
			logger.Info(context.Background(), "job event", fields...)

			require.Equal(t, 1, logs.Len())
			rawAt, ok := logs.All()[0].ContextMap()[logging.EventAtKey].(string)
			require.True(t, ok)

			eventAt, err := time.Parse(time.RFC3339Nano, rawAt)
			require.NoError(t, err)
			assert.False(t, eventAt.Before(before))
			assert.False(t, eventAt.After(after))
		})
	})
}
