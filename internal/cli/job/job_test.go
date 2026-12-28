package job

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testGrace は、テスト用の停止猶予（APP_SHUTDOWN_TIMEOUT 相当）です。
const testGrace = 30 * time.Second

// recordingStop は、呼び出し回数・停止用 context の期限・ctx のエラー状態を記録するフェイクの停止関数です。
type recordingStop struct {
	calls       int
	hasDeadline bool
	deadline    time.Time
	ctxErr      error // fn 呼び出し時点の停止用 context のエラー状態
	err         error // fn が返す停止エラー（nil なら成功）
}

// makeStart は、固定の done チャネルを返すフェイクの開始関数を生成します。
func makeStart(done <-chan error) StartFunc {
	return func(_ context.Context, _ string, _ []string) <-chan error {
		return done
	}
}

func (r *recordingStop) fn() StopFunc {
	return func(c context.Context) error {
		r.calls++
		r.deadline, r.hasDeadline = c.Deadline()
		r.ctxErr = c.Err()
		return r.err
	}
}

func Test_runJob(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タイムアウト未指定でジョブ完了時はその結果を返し停止する", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			done <- nil
			stop := &recordingStop{}

			err := runJob(context.Background(), "j", nil, 0, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.NoError(t, err)
			assert.Equal(t, 1, stop.calls, "停止処理が呼ばれること")
		})

		t.Run("タイムアウト指定でも期限内に完了すればジョブ結果を返す", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			done <- nil
			stop := &recordingStop{}

			err := runJob(context.Background(), "j", nil, 10*time.Second, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.NoError(t, err)
			assert.Equal(t, 1, stop.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("タイムアウト未指定でジョブがエラーを返すとそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			jobErr := xerrors.New("job failed")
			done := make(chan error, 1)
			done <- jobErr
			stop := &recordingStop{}

			err := runJob(context.Background(), "j", nil, 0, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, jobErr)
			assert.Equal(t, 1, stop.calls)
		})

		t.Run("タイムアウト指定でも期限内にジョブがエラー完了すればそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			jobErr := xerrors.New("job failed")
			done := make(chan error, 1)
			done <- jobErr
			stop := &recordingStop{}

			err := runJob(context.Background(), "j", nil, 10*time.Second, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, jobErr)
			assert.Equal(t, 1, stop.calls)
		})

		t.Run("タイムアウト発火時はDeadlineExceededを返し停止に新しい猶予を与える", func(t *testing.T) {
			t.Parallel()

			done := make(chan error) // 送信されない
			stop := &recordingStop{}

			err := runJob(context.Background(), "j", nil, 20*time.Millisecond, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, 1, stop.calls)
			require.True(t, stop.hasDeadline)
			assert.Greater(t, time.Until(stop.deadline), testGrace/2)
		})

		t.Run("親contextキャンセル時はそのエラーを返し停止処理を流す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error) // 送信されない
			stop := &recordingStop{}

			cancel()

			err := runJob(ctx, "j", nil, 10*time.Second, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, stop.calls)
		})

		t.Run("タイムアウト未指定でも待機中の親contextキャンセルでそのエラーを返し停止に新しい猶予を与える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(time.Minute, cancel)
				stop := &recordingStop{}

				err := runJob(ctx, "j", nil, 0, stopgrace.New(testGrace), makeStart(make(chan error)), stop.fn())

				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, 1, stop.calls)
				require.NoError(t, stop.ctxErr)
				assert.Equal(t, testGrace, time.Until(stop.deadline))
			})
		})

		t.Run("負のタイムアウトは期限なしとして扱い待機中の親contextキャンセルのエラーを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(time.Minute, cancel)
				startedAt := time.Now()
				stop := &recordingStop{}

				err := runJob(ctx, "j", nil, -time.Second, stopgrace.New(testGrace), makeStart(make(chan error)), stop.fn())

				require.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, time.Minute, time.Since(startedAt))
			})
		})

		t.Run("タイムアウト未指定で親contextキャンセルかつ停止失敗時は両方のエラーが取れる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				stopErr := xerrors.New("stop failed")
				stop := &recordingStop{err: stopErr}

				err := runJob(ctx, "j", nil, 0, stopgrace.New(testGrace), makeStart(make(chan error)), stop.fn())

				require.ErrorIs(t, err, context.Canceled)
				require.ErrorIs(t, err, stopErr)
			})
		})

		t.Run("親contextキャンセル後の停止中に届いたジョブのエラーは含めず中断のエラーを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				jobErr := xerrors.New("job failed")
				done := make(chan error, 1)
				stop := func(context.Context) error {
					done <- jobErr
					return nil
				}

				err := runJob(ctx, "j", nil, 0, stopgrace.New(testGrace), makeStart(done), stop)

				require.ErrorIs(t, err, context.Canceled)
				require.NotErrorIs(t, err, jobErr)
				assert.Len(t, done, 1)
			})
		})

		t.Run("待機を始めた後に届いた本体の失敗を、停止の失敗と合わせて返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				jobErr, stopErr := xerrors.New("job failed"), xerrors.New("stop failed")
				start := func(context.Context, string, []string) <-chan error {
					done := make(chan error, 1)
					time.AfterFunc(time.Hour, func() { done <- jobErr })

					return done
				}
				stops := 0
				stop := func(context.Context) error { stops++; return stopErr }

				err := runJob(t.Context(), "j", nil, 0, stopgrace.New(testGrace), start, stop)
				require.ErrorIs(t, err, jobErr)
				require.ErrorIs(t, err, stopErr)
				assert.Equal(t, 1, stops)
			})
		})

		t.Run("起動の失敗は、同時に届いた親contextのキャンセルに負けずに返る", func(t *testing.T) {
			t.Parallel()

			startErr := xerrors.New("start failed")

			// 選ばれ方が偶然に左右される作りに戻れば、繰り返しのどこかで失敗する。
			for range 100 {
				ctx, cancel := context.WithCancel(context.Background())
				start := func(context.Context, string, []string) <-chan error {
					cancel()
					done := make(chan error, 1)
					done <- startErr

					return done
				}

				require.ErrorIs(t, runJob(ctx, "j", nil, 0, stopgrace.New(testGrace), start, (&recordingStop{}).fn()), startErr)
			}
		})

		t.Run("本体成功でも停止が失敗すれば停止エラーを返す", func(t *testing.T) {
			t.Parallel()

			stopErr := xerrors.New("stop failed")
			done := make(chan error, 1)
			done <- nil
			stop := &recordingStop{err: stopErr}

			err := runJob(context.Background(), "j", nil, 0, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, stopErr)
		})

		t.Run("本体と停止がともに失敗すれば両方のエラーが取れる", func(t *testing.T) {
			t.Parallel()

			jobErr := xerrors.New("job failed")
			stopErr := xerrors.New("stop failed")
			done := make(chan error, 1)
			done <- jobErr
			stop := &recordingStop{err: stopErr}

			err := runJob(context.Background(), "j", nil, 0, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, jobErr)
			require.ErrorIs(t, err, stopErr)
		})

		t.Run("タイムアウト発火かつ停止失敗時は両方のエラーが取れる", func(t *testing.T) {
			t.Parallel()

			stopErr := xerrors.New("stop failed")
			done := make(chan error) // 送信されない
			stop := &recordingStop{err: stopErr}

			err := runJob(context.Background(), "j", nil, 20*time.Millisecond, stopgrace.New(testGrace), makeStart(done), stop.fn())

			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorIs(t, err, stopErr)
		})
	})
}

func Test_gracefulStop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親ctxがキャンセル済みでも停止用ctxは全猶予を持ち期限切れでない", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			stop := &recordingStop{}

			_ = gracefulStop(ctx, stopgrace.New(testGrace), stop.fn())

			assert.Equal(t, 1, stop.calls, "停止処理が呼ばれること")
			require.True(t, stop.hasDeadline, "停止用 context に deadline があること")
			require.NoError(t, stop.ctxErr, "停止用 context が期限切れでないこと")
			assert.Greater(t, time.Until(stop.deadline), testGrace/2, "grace 相当の猶予が残っていること")
		})

		t.Run("起動の途中で始まった猶予は延ばさず、残りだけを停止に渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace, stop := stopgrace.New(testGrace), &recordingStop{}
				deadline := grace.Begin()
				time.Sleep(testGrace / 3)

				require.NoError(t, gracefulStop(t.Context(), grace, stop.fn()))
				assert.Equal(t, deadline, stop.deadline)
			})
		})
	})
}

func TestRunJobWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("provideで取得したstart/stopをrunJobへ渡し結果を返す", func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)
			done <- nil
			stop := &recordingStop{}

			provide := func() (StartFunc, StopFunc) {
				return makeStart(done), stop.fn()
			}

			err := RunJobWith(context.Background(), "j", nil, 0, stopgrace.New(testGrace), provide)

			require.NoError(t, err)
			assert.Equal(t, 1, stop.calls, "provide 由来の停止処理が呼ばれること")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したcontextのキャンセルで待機を終え停止する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(time.Minute, cancel)
				stop := &recordingStop{}

				err := RunJobWith(ctx, "j", nil, 0, stopgrace.New(testGrace), func() (StartFunc, StopFunc) {
					return makeStart(make(chan error)), stop.fn()
				})

				require.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, 1, stop.calls)
			})
		})
	})
}
