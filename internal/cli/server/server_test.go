package server

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

				require.NoError(t, RunServer(ctx, NewStopGrace(testGrace), AppFuncs{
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

				require.NoError(t, RunServer(ctx, NewStopGrace(testGrace), AppFuncs{
					Start: func(context.Context) error { return nil },
					Stop:  func(context.Context) error { stops++; return nil },
				}))
				assert.Equal(t, 1, stops)
			})
		})

		t.Run("停止の求めで起動をやめて片付いていれば、本体は止めず補助サーバーだけを止めて nil を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			grace := NewStopGrace(testGrace)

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

				require.NoError(t, RunServer(ctx, NewStopGrace(testGrace), AppFuncs{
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
			err := RunServer(ctx, NewStopGrace(testGrace), AppFuncs{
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
			err := RunServer(t.Context(), NewStopGrace(testGrace), AppFuncs{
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

				err := RunServer(ctx, NewStopGrace(testGrace), AppFuncs{
					Start: func(context.Context) error { return nil },
					Stop:  func(context.Context) error { return stopErr },
				})
				require.ErrorIs(t, err, stopErr)
			})
		})
	})
}

func Test_startWithinGrace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シグナルを引き継がず、値だけを引き継いだ context で起動する", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "value"))

			started, err := startWithinGrace(ctx, NewStopGrace(testGrace), func(ctx context.Context) error {
				cancel()
				assert.Equal(t, "value", ctx.Value(ctxKey{}))

				return ctx.Err()
			})
			require.NoError(t, err)
			assert.True(t, started)
		})

		t.Run("シグナルも失敗も無ければ、起動に時間の上限は無い", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				started, err := startWithinGrace(t.Context(), NewStopGrace(testGrace), func(ctx context.Context) error {
					time.Sleep(10 * testGrace)

					return ctx.Err()
				})
				require.NoError(t, err)
				assert.True(t, started)
			})
		})

		t.Run("停止の求めで起動をやめた理由だけが返れば、起動を終えていないことだけを返す", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)

			started, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
				grace.Begin()

				return grace.StopRequested()
			})
			require.NoError(t, err)
			assert.False(t, started)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動をやめた理由に片付けの失敗が加わっていれば、その失敗を返す", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			closeErr := xerrors.New("close failed")

			started, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
				grace.Begin()

				return xerrors.Join(grace.StopRequested(), closeErr)
			})
			require.ErrorIs(t, err, closeErr)
			assert.False(t, started)
		})

		t.Run("起動をやめた理由と文言が同じだけの失敗は、失敗として返す", func(t *testing.T) {
			t.Parallel()

			lookalike := xerrors.New(stopRequestedError{}.Error())

			_, err := startWithinGrace(t.Context(), NewStopGrace(testGrace), func(context.Context) error { return lookalike })
			require.ErrorIs(t, err, lookalike)
		})

		t.Run("起動をやめた理由だけが返っても、記録済みの失敗があればそれを返す", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			teardownErr := xerrors.New("teardown failed")

			_, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
				grace.Fail(teardownErr)

				return grace.StopRequested()
			})
			require.ErrorIs(t, err, teardownErr)
		})

		t.Run("起動をやめた理由だけが返っても、期限に達していれば期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)

				_, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
					grace.Begin()
					time.Sleep(testGrace)

					return grace.StopRequested()
				})
				require.ErrorIs(t, err, context.DeadlineExceeded)
			})
		})

		t.Run("期限の前に巻き戻しが終われば、待たずに起動のエラーだけを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				startErr := xerrors.New("start failed")
				begin := time.Now()

				_, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
					grace.Fail(startErr)
					time.Sleep(time.Second)

					return startErr
				})

				require.ErrorIs(t, err, startErr)
				require.NotErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, time.Second, time.Since(begin))
			})
		})

		t.Run("失敗から猶予 1 回分で context を終わらせ、記録済みの失敗と期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				startErr, teardownErr := xerrors.New("start failed"), xerrors.New("teardown failed")
				begin := time.Now()

				_, err := startWithinGrace(t.Context(), grace, func(ctx context.Context) error {
					grace.Fail(startErr)
					time.Sleep(20 * time.Second)
					grace.Fail(teardownErr)
					<-ctx.Done()

					return ctx.Err()
				})

				require.ErrorIs(t, err, startErr)
				require.ErrorIs(t, err, teardownErr)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, testGrace, time.Since(begin))
			})
		})

		t.Run("期限の直前に戻れば期限切れにせず、期限に達して戻れば見張りの動く順によらず期限切れにする", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				startErr := xerrors.New("start failed")
				startTaking := func(timeout, d time.Duration) error {
					grace := NewStopGrace(timeout)

					_, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
						grace.Fail(startErr)
						time.Sleep(d)

						return startErr
					})

					return err
				}

				before := startTaking(testGrace, testGrace-time.Nanosecond)
				require.ErrorIs(t, before, startErr)
				require.NotErrorIs(t, before, context.DeadlineExceeded)

				// 猶予 0 なら、失敗を記録した時点で期限に達している。見張りが先に cancel するかは実行ごとに変わるので、繰り返す。
				for range 100 {
					reached := startTaking(0, 0)
					require.ErrorIs(t, reached, startErr)
					require.ErrorIs(t, reached, context.DeadlineExceeded)
				}
			})
		})

		t.Run("起動のエラーに含まれる記録済みの失敗は、重ねて入れない", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			startErr := xerrors.New("start failed")

			_, err := startWithinGrace(t.Context(), grace, func(context.Context) error {
				grace.Fail(startErr)

				return xerrors.Wrap(startErr, "fx")
			})

			require.ErrorIs(t, err, startErr)
			assert.Equal(t, 1, strings.Count(err.Error(), "start failed"))
		})

		t.Run("シグナルの後に起動が失敗しても、シグナルからの期限のまま", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				ctx, cancel := context.WithCancel(t.Context())
				startErr := xerrors.New("start failed")
				begin := time.Now()

				_, err := startWithinGrace(ctx, grace, func(ctx context.Context) error {
					cancel()
					time.Sleep(30 * time.Second)
					grace.Fail(startErr)
					<-ctx.Done()

					return ctx.Err()
				})

				require.ErrorIs(t, err, startErr)
				assert.Equal(t, testGrace, time.Since(begin))
			})
		})
	})
}

func Test_cancelAtDeadline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗の後にシグナルが来ても、失敗からの期限で cancel を呼ぶ", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				ctx, signal := context.WithCancel(t.Context())
				begin := time.Now()
				grace.Fail(xerrors.New("start failed"))
				time.AfterFunc(30*time.Second, signal)

				calls := 0
				cancelAtDeadline(ctx, grace, make(chan struct{}), func() { calls++ })

				assert.Equal(t, 1, calls)
				assert.Equal(t, testGrace, time.Since(begin))
			})
		})

		t.Run("猶予が始まる前に起動が戻れば、cancel を呼ばず猶予も始めない", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			returned := make(chan struct{})
			close(returned)

			cancelAtDeadline(t.Context(), grace, returned, func() { t.Error("cancel は呼ばれない") })

			select {
			case <-grace.begun:
				t.Error("猶予は始まらない")
			default:
			}
		})
	})
}
