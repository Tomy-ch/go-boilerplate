package stopgrace

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testGrace = 65 * time.Second

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作っただけでは猶予は始まらない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				time.Sleep(time.Hour)

				assert.Equal(t, time.Now().Add(testGrace), grace.Begin())
			})
		})
	})
}

func TestGrace_Begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 回目以降も最初の期限を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				first := grace.Begin()
				time.Sleep(10 * time.Second)

				assert.Equal(t, first, grace.Begin())
			})
		})

		t.Run("並行に呼んでも期限は 1 つに決まる", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			deadlines := make([]time.Time, 8)

			var wg sync.WaitGroup
			for i := range deadlines {
				wg.Go(func() { deadlines[i] = grace.Begin() })
			}
			wg.Wait()

			for _, d := range deadlines {
				assert.Equal(t, grace.Begin(), d)
			}
		})
	})
}

func TestGrace_Fail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の失敗で猶予が始まる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				failedAt := time.Now()
				grace.Fail(xerrors.New("start failed"))
				time.Sleep(time.Second)

				assert.Equal(t, failedAt.Add(testGrace), grace.Begin())
			})
		})

		t.Run("始まった後の失敗は期限を延ばさない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				first := grace.Begin()
				time.Sleep(time.Second)
				grace.Fail(xerrors.New("start failed"))

				assert.Equal(t, first, grace.Begin())
			})
		})

		t.Run("Begin と並行に呼んでも、期限は 1 つに決まり失敗はすべて残る", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			deadlines := make([]time.Time, 8)

			var wg sync.WaitGroup
			for i := range deadlines {
				wg.Go(func() { grace.Fail(xerrors.New("start failed")) })
				wg.Go(func() { deadlines[i] = grace.Begin() })
			}
			wg.Wait()

			assert.Len(t, grace.recorded(), len(deadlines))
			for _, d := range deadlines {
				assert.Equal(t, grace.Begin(), d)
			}
		})
	})
}

func TestGrace_StopRequested(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("猶予が始まっていなければ nil", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, New(testGrace).StopRequested())
		})

		t.Run("猶予が始まる前でもシグナルが届いていれば、やめる理由を返して猶予を始める", func(t *testing.T) {
			t.Parallel()

			signaled := make(chan struct{})
			close(signaled)
			grace := New(testGrace)
			grace.signaled = signaled

			require.ErrorIs(t, grace.StopRequested(), stopRequestedError{})
			<-grace.begun
		})

		t.Run("シグナルで猶予が始まっていれば、やめる理由を返す", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			grace.Begin()

			require.ErrorIs(t, grace.StopRequested(), stopRequestedError{})
		})
	})
}

func Test_stopRequestedError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動を終える前に停止を求められたことを述べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "stop requested before startup completed", stopRequestedError{}.Error())
		})
	})
}

func TestGrace_Expired(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限の直前までは nil、期限ちょうどからは期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				grace.Begin()

				time.Sleep(testGrace - time.Nanosecond)
				require.NoError(t, grace.Expired())
				time.Sleep(time.Nanosecond)
				require.ErrorIs(t, grace.Expired(), context.DeadlineExceeded)
			})
		})
	})
}

func TestGrace_beginLocked(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の 1 回だけ期限を決め、始まったことを知らせる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := New(testGrace)
				want := time.Now().Add(testGrace)

				assert.Equal(t, want, grace.beginLocked())
				<-grace.begun
				time.Sleep(time.Second)
				assert.Equal(t, want, grace.beginLocked())
			})
		})
	})
}

func TestGrace_expiredBy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限ちょうどから期限切れになる", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			deadline := grace.Begin()

			assert.False(t, grace.expiredBy(deadline.Add(-time.Nanosecond)))
			assert.True(t, grace.expiredBy(deadline))
		})

		t.Run("始まっていなければ期限切れにならない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, New(testGrace).expiredBy(time.Now().Add(time.Hour)))
		})
	})
}

func TestGrace_recorded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗を記録順に返す", func(t *testing.T) {
			t.Parallel()

			first, second := xerrors.New("first"), xerrors.New("second")
			grace := New(testGrace)
			grace.Begin()
			grace.Fail(first)
			grace.Fail(second)

			assert.Equal(t, []error{first, second}, grace.recorded())
		})

		t.Run("失敗が無ければ空", func(t *testing.T) {
			t.Parallel()

			grace := New(testGrace)
			grace.Begin()

			assert.Empty(t, grace.recorded())
		})
	})
}
