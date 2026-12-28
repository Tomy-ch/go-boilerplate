package stopgrace

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ctxKey struct{}

func TestGrace_Start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シグナルを引き継がず、値だけを引き継いだ context で起動する", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "value"))

			started, err := New(testGrace).Start(ctx, func(ctx context.Context) error {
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
				started, err := New(testGrace).Start(t.Context(), func(ctx context.Context) error {
					time.Sleep(10 * testGrace)

					return ctx.Err()
				})
				require.NoError(t, err)
				assert.True(t, started)
			})
		})

		t.Run("シグナルの直後に確かめても、停止の求めを見落とさず、その時点から猶予を数える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				grace := New(testGrace)
				want := time.Now().Add(testGrace)

				started, err := grace.Start(ctx, func(context.Context) error {
					cancel()

					return grace.StopRequested()
				})
				require.NoError(t, err)
				assert.False(t, started)
				assert.Equal(t, want, grace.Begin())
			})
		})

		t.Run("停止の求めで起動をやめた理由だけが返れば、起動を終えていないことだけを返す", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)

			started, err := grace.Start(t.Context(), func(context.Context) error {
				grace.Begin()

				return grace.StopRequested()
			})
			require.NoError(t, err)
			assert.False(t, started)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx がすでに終わっていれば、起動せずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			started, err := New(testGrace).Start(ctx, func(context.Context) error {
				t.Error("start は呼ばれない")

				return nil
			})
			require.ErrorIs(t, err, context.Canceled)
			assert.False(t, started)
		})

		t.Run("起動をやめた理由に片付けの失敗が加わっていれば、その失敗を返す", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			closeErr := xerrors.New("close failed")

			started, err := grace.Start(t.Context(), func(context.Context) error {
				grace.Begin()

				return xerrors.Join(grace.StopRequested(), closeErr)
			})
			require.ErrorIs(t, err, closeErr)
			assert.False(t, started)
		})

		t.Run("起動をやめた理由と文言が同じだけの失敗は、失敗として返す", func(t *testing.T) {
			t.Parallel()

			lookalike := xerrors.New(stopRequestedError{}.Error())

			_, err := New(testGrace).Start(t.Context(), func(context.Context) error { return lookalike })
			require.ErrorIs(t, err, lookalike)
		})

		t.Run("起動をやめた理由だけが返っても、記録済みの失敗があればそれを返す", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			teardownErr := xerrors.New("teardown failed")

			_, err := grace.Start(t.Context(), func(context.Context) error {
				grace.Fail(teardownErr)

				return grace.StopRequested()
			})
			require.ErrorIs(t, err, teardownErr)
		})

		t.Run("起動をやめた理由だけが返っても、期限に達していれば期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)

				_, err := grace.Start(t.Context(), func(context.Context) error {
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
				grace := New(testGrace)
				startErr := xerrors.New("start failed")
				begin := time.Now()

				_, err := grace.Start(t.Context(), func(context.Context) error {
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
				grace := New(testGrace)
				startErr, teardownErr := xerrors.New("start failed"), xerrors.New("teardown failed")
				begin := time.Now()

				_, err := grace.Start(t.Context(), func(ctx context.Context) error {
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
					grace := New(timeout)

					_, err := grace.Start(t.Context(), func(context.Context) error {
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

			grace := New(testGrace)
			startErr := xerrors.New("start failed")

			_, err := grace.Start(t.Context(), func(context.Context) error {
				grace.Fail(startErr)

				return xerrors.Wrap(startErr, "fx")
			})

			require.ErrorIs(t, err, startErr)
			assert.Equal(t, 1, strings.Count(err.Error(), "start failed"))
		})

		t.Run("シグナルの後に起動が失敗しても、シグナルからの期限のまま", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				ctx, cancel := context.WithCancel(t.Context())
				startErr := xerrors.New("start failed")
				begin := time.Now()

				_, err := grace.Start(ctx, func(ctx context.Context) error {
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

func TestGrace_cancelAtDeadline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗の後にシグナルが来ても、失敗からの期限で cancel を呼ぶ", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				ctx, signal := context.WithCancel(t.Context())
				begin := time.Now()
				grace.Fail(xerrors.New("start failed"))
				time.AfterFunc(30*time.Second, signal)

				calls := 0
				grace.cancelAtDeadline(ctx, make(chan struct{}), func() { calls++ })

				assert.Equal(t, 1, calls)
				assert.Equal(t, testGrace, time.Since(begin))
			})
		})

		t.Run("猶予が始まる前に起動が戻れば、cancel を呼ばず猶予も始めない", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			returned := make(chan struct{})
			close(returned)

			grace.cancelAtDeadline(t.Context(), returned, func() { t.Error("cancel は呼ばれない") })

			select {
			case <-grace.begun:
				t.Error("猶予は始まらない")
			default:
			}
		})
	})
}
