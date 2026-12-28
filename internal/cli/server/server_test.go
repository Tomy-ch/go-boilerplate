package server

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testGrace = 65 * time.Second

type ctxKey struct{}

func TestStartMetricsAndResolveStop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非本番モードはメトリクスを起動し停止関数を返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.App.Mode = config.DevelopmentMode })
			appCfg := config.NewApplicationConfig(cfg)

			started := false
			stopFn := func(_ context.Context) {}
			newMetrics := func() (func(), func(context.Context)) {
				return func() { started = true }, stopFn
			}

			stop := StartMetricsAndResolveStop(appCfg, newMetrics)
			assert.NotNil(t, stop, "非本番では停止関数が返ること")
			assert.True(t, started, "メトリクスサーバーが起動されること")
		})

		t.Run("本番モードはメトリクスを起動せずnilを返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.App.Mode = config.ProductionMode })
			appCfg := config.NewApplicationConfig(cfg)

			called := false
			newMetrics := func() (func(), func(context.Context)) {
				called = true
				return func() {}, func(_ context.Context) {}
			}

			stop := StartMetricsAndResolveStop(appCfg, newMetrics)
			assert.Nil(t, stop, "本番では停止関数は nil であること")
			assert.False(t, called, "本番ではメトリクス生成自体を呼ばないこと")
		})
	})
}

func TestRunServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("稼働中のシグナルから猶予を数え、補助サーバー、本体の順に同じ期限で止める", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "value"))
				time.AfterFunc(time.Hour, cancel)
				want := time.Now().Add(time.Hour + testGrace)

				var order []string
				record := func(ctx context.Context, name string) {
					order = append(order, name)
					deadline, ok := ctx.Deadline()
					assert.True(t, ok)
					assert.Equal(t, want, deadline)
					assert.Equal(t, "value", ctx.Value(ctxKey{}))
					require.NoError(t, ctx.Err())
				}

				require.NoError(t, RunServer(ctx, stopgrace.New(testGrace), AppFuncs{
					Start:       func(context.Context) error { order = append(order, "start"); return nil },
					Stop:        func(ctx context.Context) error { record(ctx, "stop"); return nil },
					StopMetrics: func(ctx context.Context) { record(ctx, "stopMetrics") },
				}))
				assert.Equal(t, []string{"start", "stopMetrics", "stop"}, order)
			})
		})

		t.Run("補助サーバーが無くても停止する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, cancel)
				stops := 0

				require.NoError(t, RunServer(ctx, stopgrace.New(testGrace), AppFuncs{
					Start: func(context.Context) error { return nil },
					Stop:  func(context.Context) error { stops++; return nil },
				}))
				assert.Equal(t, 1, stops)
			})
		})

		t.Run("停止の求めで起動をやめて片付いていれば、本体は止めず補助サーバーだけを止めて nil を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			grace := stopgrace.New(testGrace)

			var calls []string
			require.NoError(t, RunServer(ctx, grace, AppFuncs{
				Start: func(context.Context) error {
					cancel()
					grace.Begin()

					return grace.StopRequested()
				},
				Stop:        func(context.Context) error { calls = append(calls, "stop"); return nil },
				StopMetrics: func(context.Context) { calls = append(calls, "stopMetrics") },
			}))
			assert.Equal(t, []string{"stopMetrics"}, calls)
		})

		t.Run("起動の途中のシグナルの後に起動が成功で戻れば、シグナルから数えた期限で 1 回止める", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(5*time.Second, cancel)
				want := time.Now().Add(5*time.Second + testGrace)
				stops := 0

				require.NoError(t, RunServer(ctx, stopgrace.New(testGrace), AppFuncs{
					Start: func(ctx context.Context) error {
						time.Sleep(30 * time.Second)

						return ctx.Err()
					},
					Stop: func(ctx context.Context) error {
						stops++
						deadline, _ := ctx.Deadline()
						assert.Equal(t, want, deadline)

						return nil
					},
				}))
				assert.Equal(t, 1, stops)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の前にシグナルが来ていれば、起動せず補助サーバーだけを止める", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			var calls []string
			err := RunServer(ctx, stopgrace.New(testGrace), AppFuncs{
				Start:       func(context.Context) error { calls = append(calls, "start"); return nil },
				Stop:        func(context.Context) error { calls = append(calls, "stop"); return nil },
				StopMetrics: func(context.Context) { calls = append(calls, "stopMetrics") },
			})

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"stopMetrics"}, calls)
		})

		t.Run("起動に失敗したら、本体は止めず補助サーバーを止めてそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			startErr := xerrors.New("start failed")

			var calls []string
			err := RunServer(t.Context(), stopgrace.New(testGrace), AppFuncs{
				Start: func(context.Context) error { return startErr },
				Stop:  func(context.Context) error { calls = append(calls, "stop"); return nil },
				StopMetrics: func(ctx context.Context) {
					calls = append(calls, "stopMetrics")
					_, ok := ctx.Deadline()
					assert.True(t, ok)
				},
			})

			require.ErrorIs(t, err, startErr)
			assert.Equal(t, []string{"stopMetrics"}, calls)
		})

		t.Run("本体の停止の失敗を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, cancel)
				stopErr := xerrors.New("stop failed")

				err := RunServer(ctx, stopgrace.New(testGrace), AppFuncs{
					Start: func(context.Context) error { return nil },
					Stop:  func(context.Context) error { return stopErr },
				})
				require.ErrorIs(t, err, stopErr)
			})
		})
	})
}
