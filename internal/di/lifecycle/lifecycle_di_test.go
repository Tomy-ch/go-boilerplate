package lifecycle

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

func TestModule(t *testing.T) {
	t.Parallel()

	deps := func(t *testing.T) fx.Option {
		t.Helper()

		return fx.Options(
			fx.Supply(config.NewApplicationConfig(config.MockConfigForTest(t))),
			fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録した start と stop が、app の起動と停止で 1 回ずつ呼ばれる", func(t *testing.T) {
			t.Parallel()

			var started, stopped int

			app := fx.New(
				Module(),
				deps(t),
				fx.Invoke(func(r Registrar) {
					r.RegisterStop(func(context.Context) error { stopped++; return nil })
					r.RegisterStart(func(context.Context) error { started++; return nil })
				}),
				fx.NopLogger,
			)

			require.NoError(t, app.Start(t.Context()))
			assert.Equal(t, 1, started)
			assert.Zero(t, stopped)

			require.NoError(t, app.Stop(t.Context()))
			assert.Equal(t, 1, stopped)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("構築に失敗すると登録済みの stop を 1 回だけ呼び、その後に app を止めても呼び直さない", func(t *testing.T) {
			t.Parallel()

			errBuild := xerrors.New("build failed")
			var stopped int

			app := fx.New(
				Module(),
				deps(t),
				fx.Invoke(
					func(r Registrar) { r.RegisterStop(func(context.Context) error { stopped++; return nil }) },
					func() error { return errBuild },
				),
				fx.NopLogger,
			)

			require.ErrorIs(t, app.Err(), errBuild)
			assert.Equal(t, 1, stopped)

			require.ErrorIs(t, app.Start(t.Context()), errBuild)
			require.NoError(t, app.Stop(t.Context()))
			assert.Equal(t, 1, stopped)
		})

		t.Run("停止の猶予が 10 秒より長いと、片付けの期限は 10 秒になる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				assert.Equal(t, 10*time.Second, cleanupTimeLeft(t, 65*time.Second))
			})
		})

		t.Run("停止の猶予が 10 秒より短いと、片付けの期限は停止の猶予になる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				assert.Equal(t, 5*time.Second, cleanupTimeLeft(t, 5*time.Second))
			})
		})
	})
}

// cleanupTimeLeft は、停止の猶予が shutdown のときに、構築の失敗で呼ばれた停止関数へ残っている時間を返します。
// synctest の中で呼びます。
func cleanupTimeLeft(t *testing.T, shutdown time.Duration) time.Duration {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.App.ShutdownTimeout = shutdown })
	errBuild := xerrors.New("build failed")
	var left time.Duration

	app := fx.New(
		Module(),
		fx.Supply(config.NewApplicationConfig(cfg)),
		fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
		fx.Invoke(
			func(r Registrar) {
				r.RegisterStop(func(ctx context.Context) error {
					deadline, ok := ctx.Deadline()
					assert.True(t, ok)
					left = time.Until(deadline)

					return nil
				})
			},
			func() error { return errBuild },
		),
		fx.NopLogger,
	)
	require.ErrorIs(t, app.Err(), errBuild)

	return left
}
