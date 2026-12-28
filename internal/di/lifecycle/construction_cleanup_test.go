package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

func Test_constructionCleanup_HandleError(t *testing.T) {
	t.Parallel()

	errBuild := xerrors.New("build failed")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録の逆順に、timeout の期限を付けて呼び、2 度目は何も呼ばない", func(t *testing.T) {
			t.Parallel()

			var (
				order     []string
				remaining time.Duration
			)
			c := &constructionCleanup{timeout: time.Hour, stops: []func(context.Context) error{
				func(context.Context) error { order = append(order, "first"); return nil },
				func(ctx context.Context) error {
					order = append(order, "second")
					deadline, ok := ctx.Deadline()
					assert.True(t, ok)
					remaining = time.Until(deadline)

					return nil
				},
			}}

			c.HandleError(errBuild)
			c.HandleError(errBuild)

			assert.Equal(t, []string{"second", "first"}, order)
			assert.InDelta(t, time.Hour, remaining, float64(time.Minute))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片付けの 1 つが失敗したら、ログに残して残りを呼ぶ", func(t *testing.T) {
			t.Parallel()

			log, logs := logging.NewObservedTestLogger(t)
			var called bool
			c := &constructionCleanup{log: log, timeout: time.Hour, stops: []func(context.Context) error{
				func(context.Context) error { called = true; return nil },
				func(context.Context) error { return errBuild },
			}}

			c.HandleError(errBuild)

			assert.True(t, called)
			assert.Equal(t, 1, logs.FilterMessage("failed to release a resource after construction failed").Len())
		})
	})
}

func Test_cleanupRegistrar_RegisterStart(t *testing.T) {
	t.Parallel()

	inner := mock_lifecycle.NewMockRegistrar(gomock.NewController(t))
	inner.EXPECT().RegisterStart(gomock.Any()).Times(1)
	r := cleanupRegistrar{Registrar: inner, cleanup: &constructionCleanup{}}

	r.RegisterStart(func(context.Context) error { return nil })

	assert.True(t, r.cleanup.sealed)
}

func Test_cleanupRegistrar_RegisterStop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の RegisterStart より前に登録された停止だけを、構築の失敗で片付ける", func(t *testing.T) {
			t.Parallel()

			var order []string
			stop := func(name string) func(context.Context) error {
				return func(context.Context) error { order = append(order, name); return nil }
			}
			inner := mock_lifecycle.NewMockRegistrar(gomock.NewController(t))
			inner.EXPECT().RegisterStart(gomock.Any()).Times(1)
			inner.EXPECT().RegisterStop(gomock.Any()).Times(2)
			r := cleanupRegistrar{Registrar: inner, cleanup: &constructionCleanup{timeout: time.Hour}}

			r.RegisterStop(stop("before"))
			r.RegisterStart(func(context.Context) error { return nil })
			r.RegisterStop(stop("after"))
			r.cleanup.HandleError(nil)

			assert.Equal(t, []string{"before"}, order)
		})
	})
}
