package server

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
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
