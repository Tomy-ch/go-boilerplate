package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/pkg/xerrors"
)

// testGrace は、テスト用の停止猶予（APP_SHUTDOWN_TIMEOUT 相当）です。
const testGrace = 30 * time.Second

func Test_runWorker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SIGTERM(ctx 完了)で停止し nil を返す", func(t *testing.T) {
			t.Parallel()

			// engine は drain 完了時に done へ結果（clean stop=nil）を書く。
			done := make(chan error, 1)
			var stopped atomic.Bool
			start := func(context.Context, string) <-chan error {
				return done
			}
			stop := func(context.Context) error {
				stopped.Store(true)
				done <- nil // drain 完了で engine が結果を書く
				return nil
			}

			ctx, cancel := context.WithCancel(context.Background())
			cancel() // SIGTERM 相当

			err := runWorker(ctx, "w", stopgrace.New(testGrace), start, stop)

			require.NoError(t, err)
			assert.True(t, stopped.Load())
		})

		t.Run("停止処理には、親の値を引き継ぎ、親がキャンセル済みでも有効で、graceを期限とするcontextを渡す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				type ctxKey struct{}
				var (
					value       any
					stopErr     error
					remaining   time.Duration
					hasDeadline bool
				)
				done := make(chan error, 1)
				start := func(context.Context, string) <-chan error { return done }
				stop := func(ctx context.Context) error {
					value = ctx.Value(ctxKey{})
					stopErr = ctx.Err()
					var deadline time.Time
					deadline, hasDeadline = ctx.Deadline()
					remaining = time.Until(deadline)
					done <- nil
					return nil
				}
				ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "trace"))
				time.AfterFunc(2*testGrace, cancel) // grace より長く動いた後の停止

				require.NoError(t, runWorker(ctx, "w", stopgrace.New(testGrace), start, stop))

				require.NoError(t, stopErr)
				assert.True(t, hasDeadline)
				assert.Equal(t, testGrace, remaining)
				assert.Equal(t, "trace", value)
			})
		})

		t.Run("停止処理が失敗しても、実行結果がnilならnilを返す", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			start := func(context.Context, string) <-chan error { return done }
			stop := func(context.Context) error {
				done <- nil
				return xerrors.New("stop failed")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.NoError(t, runWorker(ctx, "w", stopgrace.New(testGrace), start, stop))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("engine 自走停止時は done のエラーを返し stop も呼ぶ", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("fatal")
			done := make(chan error, 1)
			done <- wantErr
			var stopped atomic.Bool
			start := func(context.Context, string) <-chan error { return done }
			stop := func(context.Context) error {
				stopped.Store(true)
				done <- xerrors.New("unread")
				return nil
			}

			err := runWorker(context.Background(), "w", stopgrace.New(testGrace), start, stop)

			require.ErrorIs(t, err, wantErr)
			assert.True(t, stopped.Load())
			assert.Len(t, done, 1, "自走停止の後は done を読まないこと")
		})

		t.Run("SIGTERM と drain 中の Fatal が競合しても Fatal を取りこぼさない", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("fatal during drain")
			done := make(chan error, 1)
			start := func(context.Context, string) <-chan error { return done }
			stop := func(context.Context) error {
				done <- wantErr // drain 完了後に Fatal を報告
				return nil
			}

			ctx, cancel := context.WithCancel(context.Background())
			cancel() // SIGTERM 相当

			err := runWorker(ctx, "w", stopgrace.New(testGrace), start, stop)

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("結果が届かなければ、停止処理に使った時間も含めてgraceで打ち切りerrResultTimeoutを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start := func(context.Context, string) <-chan error { return make(chan error) }
				stop := func(context.Context) error {
					time.Sleep(testGrace / 2)
					return nil
				}
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				began := time.Now()

				err := runWorker(ctx, "w", stopgrace.New(testGrace), start, stop)

				require.ErrorIs(t, err, errResultTimeout)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, testGrace, time.Since(began))
			})
		})

		t.Run("停止処理が期限まで続いても、届いている結果を返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				wantErr := xerrors.New("fatal")
				done := make(chan error, 1)
				start := func(context.Context, string) <-chan error { return done }
				stop := func(ctx context.Context) error {
					<-ctx.Done()
					done <- wantErr
					return ctx.Err()
				}
				ctx, cancel := context.WithCancel(context.Background())
				cancel()

				require.ErrorIs(t, runWorker(ctx, "w", stopgrace.New(testGrace), start, stop), wantErr)
			})
		})

		t.Run("停止処理の後に遅れて届いた結果を、期限を待たずに返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				wantErr := xerrors.New("fatal")
				done := make(chan error, 1)
				start := func(context.Context, string) <-chan error { return done }
				stop := func(context.Context) error {
					time.AfterFunc(testGrace/4, func() { done <- wantErr })
					return nil
				}
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				began := time.Now()

				require.ErrorIs(t, runWorker(ctx, "w", stopgrace.New(testGrace), start, stop), wantErr)

				assert.Equal(t, testGrace/4, time.Since(began))
			})
		})

		t.Run("起動の失敗で始まった猶予の期限を、停止処理が引き継ぐ", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				startErr := xerrors.New("start failed")
				grace := stopgrace.New(testGrace)
				failedAt := time.Now()
				var deadline time.Time
				start := func(context.Context, string) <-chan error {
					grace.Fail(startErr)
					time.Sleep(testGrace / 3)
					done := make(chan error, 1)
					done <- startErr
					return done
				}
				stop := func(ctx context.Context) error {
					deadline, _ = ctx.Deadline()
					return nil
				}

				require.ErrorIs(t, runWorker(t.Context(), "w", grace, start, stop), startErr)

				assert.Equal(t, failedAt.Add(testGrace), deadline)
			})
		})

		t.Run("engine が自走停止したときは、その時点から猶予を数える", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				wantErr := xerrors.New("fatal")
				want := time.Now().Add(time.Hour + testGrace)
				var deadline time.Time
				done := make(chan error, 1)
				start := func(context.Context, string) <-chan error {
					time.AfterFunc(time.Hour, func() { done <- wantErr })
					return done
				}
				stop := func(ctx context.Context) error {
					deadline, _ = ctx.Deadline()
					return nil
				}

				require.ErrorIs(t, runWorker(t.Context(), "w", stopgrace.New(testGrace), start, stop), wantErr)

				assert.Equal(t, want, deadline)
			})
		})

		t.Run("停止処理が失敗しても、実行結果だけを返す", func(t *testing.T) {
			t.Parallel()

			wantErr, stopErr := xerrors.New("fatal"), xerrors.New("stop failed")
			done := make(chan error, 1)
			start := func(context.Context, string) <-chan error { return done }
			stop := func(context.Context) error {
				done <- wantErr
				return stopErr
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := runWorker(ctx, "w", stopgrace.New(testGrace), start, stop)

			require.ErrorIs(t, err, wantErr)
			require.NotErrorIs(t, err, stopErr)
		})
	})
}

func Test_awaitResult(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限の前に届いたnilを返す", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			done <- nil

			require.NoError(t, awaitResult(context.Background(), done))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が過ぎていても、届いている結果を期限切れより優先する", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("fatal")
			ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
			defer cancel()

			// select はどちらの case も選び得るため、期限の側を通る回が入るまで繰り返す。
			for range 100 {
				done := make(chan error, 1)
				done <- wantErr

				require.ErrorIs(t, awaitResult(ctx, done), wantErr)
			}
		})

		t.Run("期限までに結果が届かなければerrResultTimeoutを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
			defer cancel()

			err := awaitResult(ctx, make(chan error))

			require.ErrorIs(t, err, errResultTimeout)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}

func TestRunWorkerWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("provideで取得したstart/stopをrunWorkerへ渡し結果を返す", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			var stopped atomic.Bool
			start := func(context.Context, string) <-chan error { return done }
			grace := stopgrace.New(testGrace)
			want := grace.Begin()
			stop := func(ctx context.Context) error { //nolint:unparam // StopFunc シグネチャ準拠のため error を返す
				deadline, _ := ctx.Deadline()
				assert.Equal(t, want, deadline)
				stopped.Store(true)
				done <- nil // drain 完了で engine が結果を書く
				return nil
			}
			provide := func() (StartFunc, StopFunc) { return start, stop }

			ctx, cancel := context.WithCancel(context.Background())
			cancel() // SIGTERM 相当

			err := RunWorkerWith(ctx, "w", grace, provide)

			require.NoError(t, err)
			assert.True(t, stopped.Load(), "provide 由来の停止処理が呼ばれること")
		})
	})
}
