package server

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

func TestNewStopGrace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作っただけでは猶予は始まらない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				time.Sleep(time.Hour)

				assert.Equal(t, time.Now().Add(testGrace), grace.Begin())
			})
		})
	})
}

func TestStopGrace_Begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 回目以降も最初の期限を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				first := grace.Begin()
				time.Sleep(10 * time.Second)

				assert.Equal(t, first, grace.Begin())
			})
		})

		t.Run("並行に呼んでも期限は 1 つに決まる", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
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

func TestStopGrace_Fail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の失敗で猶予が始まる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				failedAt := time.Now()
				grace.Fail(xerrors.New("start failed"))
				time.Sleep(time.Second)

				assert.Equal(t, failedAt.Add(testGrace), grace.Begin())
			})
		})

		t.Run("始まった後の失敗は期限を延ばさない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				first := grace.Begin()
				time.Sleep(time.Second)
				grace.Fail(xerrors.New("start failed"))

				assert.Equal(t, first, grace.Begin())
			})
		})

		t.Run("Begin と並行に呼んでも、期限は 1 つに決まり失敗はすべて残る", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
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

func TestStopGrace_StopRequested(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("猶予が始まっていなければ nil", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, NewStopGrace(testGrace).StopRequested())
		})

		t.Run("シグナルで猶予が始まっていれば、やめる理由を返す", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			grace.Begin()

			require.ErrorIs(t, grace.StopRequested(), stopRequestedError{})
		})
	})
}

func Test_stopRequestedError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTP を開く前に停止を求められたことを述べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "stop requested before http was opened", stopRequestedError{}.Error())
		})
	})
}

func TestStopGrace_Expired(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限の直前までは nil、期限ちょうどからは期限切れを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				grace.Begin()

				time.Sleep(testGrace - time.Nanosecond)
				require.NoError(t, grace.Expired())
				time.Sleep(time.Nanosecond)
				require.ErrorIs(t, grace.Expired(), context.DeadlineExceeded)
			})
		})
	})
}

func TestStopGrace_beginLocked(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の 1 回だけ期限を決め、始まったことを知らせる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				grace := NewStopGrace(testGrace)
				want := time.Now().Add(testGrace)

				assert.Equal(t, want, grace.beginLocked())
				<-grace.begun
				time.Sleep(time.Second)
				assert.Equal(t, want, grace.beginLocked())
			})
		})
	})
}

func TestStopGrace_expiredBy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限ちょうどから期限切れになる", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			deadline := grace.Begin()

			assert.False(t, grace.expiredBy(deadline.Add(-time.Nanosecond)))
			assert.True(t, grace.expiredBy(deadline))
		})

		t.Run("始まっていなければ期限切れにならない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, NewStopGrace(testGrace).expiredBy(time.Now().Add(time.Hour)))
		})
	})
}

func TestStopGrace_recorded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗を記録順に返す", func(t *testing.T) {
			t.Parallel()

			first, second := xerrors.New("first"), xerrors.New("second")
			grace := NewStopGrace(testGrace)
			grace.Begin()
			grace.Fail(first)
			grace.Fail(second)

			assert.Equal(t, []error{first, second}, grace.recorded())
		})

		t.Run("失敗が無ければ空", func(t *testing.T) {
			t.Parallel()

			grace := NewStopGrace(testGrace)
			grace.Begin()

			assert.Empty(t, grace.recorded())
		})
	})
}
