package di

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/mock/gomock"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/internal/cli/stopgrace"
	config "go-boilerplate/internal/config"
	outboxengine "go-boilerplate/internal/controller/outbox"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/module"
	"go-boilerplate/internal/di/outboxrelay/hook"
	"go-boilerplate/internal/infrastructure/publisher"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	mock_relay "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// newReplay は、messageID を対象に 1 回だけ呼ばれ、fn の結果を返す ReplayUsecase を返します。
func newReplay(t *testing.T, messageID *uuid.UUID, fn func(context.Context) (int64, error)) outboxuc.ReplayUsecase {
	t.Helper()

	replay := mock_relay.NewMockReplayUsecase(gomock.NewController(t))
	replay.EXPECT().ReplayDead(gomock.Any(), messageID).
		DoAndReturn(func(ctx context.Context, _ *uuid.UUID) (int64, error) { return fn(ctx) })

	return replay
}

func TestNewOutboxRelayCore(t *testing.T) {
	t.Parallel()

	core := NewOutboxRelayCore(config.Config{}, outboxbndry.ChannelHTTP, stopgrace.New(time.Minute))
	require.NoError(t, fx.ValidateApp(core, fx.WithLogger(NewFxEventLogger)))
}

func TestNewOutboxRelayCore_ReleasesOnConstructionFailure(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
	t.Setenv("ENDPOINT_OUTBOX", "http://localhost:9999")

	errBuild := xerrors.New("build failed")
	app := fx.New(
		NewOutboxRelayCore(loadConfig(t), outboxbndry.ChannelHTTP, stopgrace.New(time.Minute)),
		releasedOnce(t),
		fx.Invoke(func() error { return errBuild }),
		fx.NopLogger,
	)

	require.ErrorIs(t, app.Err(), errBuild)
	require.NoError(t, app.Stop(t.Context()))
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func Test_outboxRelayCommonOptions_ReleasesOnConstructionFailure(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	// RunOutboxReplay と同じく、最後の fx.Populate が解決に失敗する形にする。
	var engine *outboxengine.Engine
	app := fx.New(
		fx.Options(outboxRelayCommonOptions(loadConfig(t))...),
		releasedOnce(t),
		fx.Populate(&engine),
		fx.NopLogger,
	)

	require.ErrorContains(t, app.Err(), "missing type: *outbox.Engine")
	require.NoError(t, app.Stop(t.Context()))
}

func TestNewOutboxRelayApp(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("有効な ENDPOINT_OUTBOX なら relay app が起動可能", func(t *testing.T) {
			// 送信先の検証対象は HTTP 経路なので、判別子を明示して env の既定に依存させない。
			t.Setenv("OUTBOX_PUBLISHER", "http")
			t.Setenv("ENDPOINT_OUTBOX", "http://localhost:9999")
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "123s")

			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.ChannelHTTP, stopgrace.New(time.Minute))

			// fx.New はコンストラクタ（publisher.New 等）を実行しエラーを app.Err() に格納する。
			require.NoError(t, app.Err())
			assert.Equal(t, 123*time.Second, app.StopTimeout())
		})

		t.Run("realtime チャネルは EventLog へ append する publisher で構築できる", func(t *testing.T) {
			t.Setenv("REALTIME_TOPIC", "arn:aws:sns:us-east-1:000000000000:realtime-fanout-test")
			t.Setenv("ENDPOINT_REALTIME_PUBSUB", "http://localhost:4100")

			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.ChannelRealtime, stopgrace.New(time.Minute))

			require.NoError(t, app.Err())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("渡した猶予が始まっていれば、配送を始めずにその理由で起動をやめる", func(t *testing.T) {
			t.Setenv("OUTBOX_PUBLISHER", "http")
			t.Setenv("ENDPOINT_OUTBOX", "http://localhost:9999")

			grace := stopgrace.New(time.Minute)
			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.ChannelHTTP, grace)
			grace.Begin()
			t.Cleanup(func() { _ = app.Stop(context.Background()) })

			err := app.Start(context.Background())
			require.ErrorIs(t, err, grace.StopRequested())
		})

		t.Run("担当する publisher module が無いチャネルは起動時に弾かれる", func(t *testing.T) {
			t.Setenv("OUTBOX_PUBLISHER", "http")
			t.Setenv("ENDPOINT_OUTBOX", "http://localhost:9999")

			// fx.ValidateApp は invoke の本体を実行しないため、ガードの検証は実際の構築で行う。
			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.Channel("unknown"), stopgrace.New(time.Minute))

			require.ErrorIs(t, app.Err(), publisher.ErrChannelUnsupported)
		})

		t.Run("realtime チャネルは REALTIME_TOPIC が空だと起動時に弾かれる", func(t *testing.T) {
			t.Setenv("REALTIME_TOPIC", "")

			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.ChannelRealtime, stopgrace.New(time.Minute))

			require.ErrorIs(t, app.Err(), module.ErrRealtimeTopicNotConfigured)
		})

		t.Run("ENDPOINT_OUTBOX が空なら起動時に弾かれる", func(t *testing.T) {
			t.Setenv("OUTBOX_PUBLISHER", "http")
			t.Setenv("ENDPOINT_OUTBOX", "")

			app := NewOutboxRelayApp(loadConfig(t), outboxbndry.ChannelHTTP, stopgrace.New(time.Minute))

			require.ErrorIs(t, app.Err(), publisher.ErrInvalidEndpoint)
		})
	})
}

//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
func TestRunOutboxReplay(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("対象のdead行が無ければ0件・エラーなしで起動から停止まで完了する", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			id := uuidtestkit.NewTestFromSalt(t, "no-such-message")
			count, err := RunOutboxReplay(ctx, loadConfig(t), &id)
			require.NoError(t, err)
			assert.Zero(t, count)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("キャンセル済みコンテキストでは、起動せずに0件と未実行のエラーを返す", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			count, err := RunOutboxReplay(ctx, loadConfig(t), nil)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorIs(t, err, errReplayNotRun)
			assert.Zero(t, count)
		})

		t.Run("渡した設定の停止猶予が0なら、停止の期限切れを返す", func(t *testing.T) {
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "0s")

			id := uuidtestkit.NewTestFromSalt(t, "no-such-message")
			_, err := RunOutboxReplay(context.Background(), loadConfig(t), &id)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, "replayed 0 outbox row(s), but cleanup failed")
		})

		t.Run("fxグラフの構築に失敗するとpanicせず0件と構築エラーを返す", func(t *testing.T) {
			// nil 参照の退行が起きても panic をこのテスト内で捕捉し、同一パッケージの後続テストを巻き込まない。
			var (
				count int64
				err   error
			)
			cfg := brokenLoggerConfig(t)
			require.NotPanics(t, func() {
				count, err = RunOutboxReplay(context.Background(), cfg, nil)
			})

			require.ErrorContains(t, err, "invalid APP_LOG_LEVEL")
			assert.Zero(t, count)
		})
	})
}

// TestOutboxRelayStopGrace は、relay の起動フック・Fx の巻き戻しと停止・RunRelay が 1 つの猶予を分け合うことを、
// 本物の Fx と起動フックをつないで確かめます。
func TestOutboxRelayStopGrace(t *testing.T) {
	t.Parallel()

	const (
		grace   = 65 * time.Second
		startup = 10 * time.Second
	)

	idle := func() {}

	// newRun は、outbox-relay コマンドと同じ流れで動かす関数と、配送を試みた回数を返します。
	// before と after は起動フックの前と後に、closeDependency は停止で呼ばれます。
	newRun := func(
		t *testing.T, before, after func(), closeDependency func(context.Context) error,
	) (func(context.Context) error, *atomic.Int32) {
		t.Helper()

		var batches atomic.Int32
		uc := mock_relay.NewMockRelayUsecase(gomock.NewController(t))
		uc.EXPECT().RelayBatch(gomock.Any(), gomock.Any()).DoAndReturn(
			func(context.Context, int32) (outboxuc.RelayResult, error) {
				batches.Add(1)
				return outboxuc.RelayResult{}, nil
			},
		).AnyTimes()
		uc.EXPECT().RecordLag(gomock.Any()).Return(nil).AnyTimes()
		uc.EXPECT().RecordBlockedStreams(gomock.Any()).Return(nil).AnyTimes()

		engine := outboxengine.NewEngine(uc, system.NewSleeper(), logging.NewTestLogger(t),
			observability.NewNoopTracerFactory(t),
			outboxengine.Settings{BatchSize: 1, PollInterval: time.Second, ErrorBackoff: time.Second})
		stopGrace := stopgrace.New(grace)
		start, stop := NewApplicationServer(fx.New(
			fx.NopLogger,
			fx.Invoke(func(lc fx.Lifecycle) {
				lc.Append(fx.StopHook(closeDependency))
				lc.Append(fx.StartHook(before))
				hook.RegisterRelayHooks(lifecycle.NewLifecycleRegistrar(lc), engine, stopGrace)
				lc.Append(fx.StartHook(after))
			}),
		))

		return func(ctx context.Context) error { return outboxcli.RunRelay(ctx, stopGrace, start, stop) }, &batches
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配送を始める直前までのシグナルでは、配送を始めずに停止フックを終えて nil を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closes := 0
				run, batches := newRun(t, signal, idle, func(ctx context.Context) error { closes++; return ctx.Err() })

				require.NoError(t, run(ctx))
				synctest.Wait()
				assert.Zero(t, batches.Load())
				assert.Equal(t, 1, closes)
			})
		})

		t.Run("配送を始めた後、起動が戻る前のシグナルでは、配送を止め、停止にはシグナルから数えた残りの猶予を渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())

				var remaining time.Duration
				run, batches := newRun(t, idle, func() { signal(); time.Sleep(startup) }, func(ctx context.Context) error {
					deadline, _ := ctx.Deadline()
					remaining = time.Until(deadline)

					return ctx.Err()
				})

				require.NoError(t, run(ctx))
				assert.Positive(t, batches.Load())
				assert.Equal(t, grace-startup, remaining)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動をやめた後の片付けの失敗を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closeErr := xerrors.New("close failed")
				run, _ := newRun(t, signal, idle, func(context.Context) error { return closeErr })

				require.ErrorIs(t, run(ctx), closeErr)
			})
		})

		t.Run("起動をやめた後の片付けが詰まれば、シグナルから数えた猶予で打ち切る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				began := time.Now()
				run, _ := newRun(t, func() { signal(); time.Sleep(startup) }, idle,
					func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })

				require.ErrorIs(t, run(ctx), context.DeadlineExceeded)
				assert.Equal(t, grace, time.Since(began))
			})
		})
	})
}

func Test_runReplayApp(t *testing.T) {
	t.Parallel()

	const (
		grace    = 65 * time.Second
		canceled = 10 * time.Second
	)

	// newApp は、起動で begin を、停止で closeDependency を呼ぶ app を返します。
	newApp := func(begin func(), closeDependency func(context.Context) error) *fx.App {
		return fx.New(fx.NopLogger, fx.Invoke(func(lc fx.Lifecycle) {
			lc.Append(fx.StartStopHook(begin, closeDependency))
		}))
	}
	idle := func() {}
	messageID := uuidtestkit.NewTestFromSalt(t, "replay")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き換えに成功した後のシグナルでは、停止処理を終えて行数を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closes := 0
				app := newApp(idle, func(ctx context.Context) error { closes++; return ctx.Err() })

				count, err := runReplayApp(ctx, app, stopgrace.New(grace), newReplay(t, &messageID, func(context.Context) (int64, error) {
					signal()

					return 3, nil
				}), &messageID)

				require.NoError(t, err)
				assert.Equal(t, int64(3), count)
				assert.Equal(t, 1, closes)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の途中のシグナルでは、書き換えを始めずに停止処理を終える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closes := 0
				app := newApp(signal, func(ctx context.Context) error { closes++; return ctx.Err() })

				count, err := runReplayApp(ctx, app, stopgrace.New(grace), mock_relay.NewMockReplayUsecase(gomock.NewController(t)), &messageID)

				require.ErrorIs(t, err, errReplayNotRun)
				assert.Zero(t, count)
				assert.Equal(t, 1, closes)
			})
		})

		t.Run("書き換えの途中のシグナルでは、取り消しにかかった時間を引いた猶予で停止し、両方の失敗を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				time.AfterFunc(time.Hour, signal)
				closeErr := xerrors.New("close failed")

				var remaining time.Duration
				app := newApp(idle, func(ctx context.Context) error {
					deadline, _ := ctx.Deadline()
					remaining = time.Until(deadline)

					return closeErr
				})

				_, err := runReplayApp(ctx, app, stopgrace.New(grace), newReplay(t, &messageID, func(ctx context.Context) (int64, error) {
					<-ctx.Done()
					time.Sleep(canceled)

					return 0, ctx.Err()
				}), &messageID)

				require.ErrorIs(t, err, errReplayOutcomeUnknown)
				require.ErrorIs(t, err, closeErr)
				assert.Equal(t, grace-canceled, remaining)
			})
		})

		t.Run("取り消しが猶予を超えると、停止フックを呼ばずに期限切れも返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				closes := 0
				app := newApp(idle, func(context.Context) error { closes++; return nil })

				_, err := runReplayApp(ctx, app, stopgrace.New(grace), newReplay(t, &messageID, func(ctx context.Context) (int64, error) {
					signal()
					time.Sleep(grace + time.Second)

					return 0, ctx.Err()
				}), &messageID)

				require.ErrorIs(t, err, errReplayOutcomeUnknown)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Zero(t, closes)
			})
		})

		t.Run("書き換えた後の停止処理に失敗すると、行数をエラーの文にも入れる", func(t *testing.T) {
			t.Parallel()

			closeErr := xerrors.New("close failed")
			app := newApp(idle, func(context.Context) error { return closeErr })

			count, err := runReplayApp(t.Context(), app, stopgrace.New(grace),
				newReplay(t, &messageID, func(context.Context) (int64, error) { return 3, nil }), &messageID)

			require.ErrorIs(t, err, closeErr)
			require.ErrorContains(t, err, "replayed 3 outbox row(s), but cleanup failed")
			assert.Equal(t, int64(3), count)
		})
	})
}

func Test_replayUnlessCanceled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功の返事を受け取っていれば、キャンセルと重なっても行数を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			count, err := replayUnlessCanceled(ctx, newReplay(t, nil, func(context.Context) (int64, error) { cancel(); return 2, nil }), nil)

			require.NoError(t, err)
			assert.Equal(t, int64(2), count)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すでにキャンセルされていれば、実行せずに未実行のエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := replayUnlessCanceled(ctx, mock_relay.NewMockReplayUsecase(gomock.NewController(t)), nil)

			require.ErrorIs(t, err, errReplayNotRun)
		})

		t.Run("途中のキャンセルによる失敗には、反映を確かめられないことを加える", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			_, err := replayUnlessCanceled(ctx, newReplay(t, nil, func(ctx context.Context) (int64, error) { cancel(); return 0, ctx.Err() }), nil)

			require.ErrorIs(t, err, errReplayOutcomeUnknown)
			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run("キャンセルと重なった通信の失敗にも、反映を確かめられないことを加える", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("connection lost")
			ctx, cancel := context.WithCancel(t.Context())
			_, err := replayUnlessCanceled(ctx, newReplay(t, nil, func(context.Context) (int64, error) { cancel(); return 0, wantErr }), nil)

			require.ErrorIs(t, err, wantErr)
			require.ErrorIs(t, err, errReplayOutcomeUnknown)
		})

		t.Run("キャンセルされていない失敗は、そのまま返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("update failed")
			_, err := replayUnlessCanceled(t.Context(), newReplay(t, nil, func(context.Context) (int64, error) { return 0, wantErr }), nil)

			require.ErrorIs(t, err, wantErr)
			require.NotErrorIs(t, err, errReplayOutcomeUnknown)
		})
	})
}

func Test_outboxRelayCommonOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("replay ワンショットが必要とする依存だけで結線が成立する", func(t *testing.T) {
			t.Parallel()

			var replay outboxuc.ReplayUsecase

			opts := append(outboxRelayCommonOptions(config.Config{}),
				fx.Populate(&replay), fx.WithLogger(NewFxEventLogger))

			require.NoError(t, fx.ValidateApp(opts...))
		})

		t.Run("relay engine は共通モジュールに含まれずOutboxRelayModuleが要る", func(t *testing.T) {
			t.Parallel()

			var engine *outboxengine.Engine

			withoutRelay := append(outboxRelayCommonOptions(config.Config{}), fx.Populate(&engine), fx.NopLogger)
			require.Error(t, fx.ValidateApp(withoutRelay...))

			withRelay := append(outboxRelayCommonOptions(config.Config{}),
				module.OutboxRelayModule(outboxbndry.ChannelHTTP, stopgrace.New(time.Minute)), fx.Populate(&engine), fx.NopLogger)
			require.NoError(t, fx.ValidateApp(withRelay...))
		})
	})
}
