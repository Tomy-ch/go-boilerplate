package lifecycle

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

func TestModule(t *testing.T) {
	t.Parallel()

	appConfig := func(t *testing.T) fx.Option {
		t.Helper()

		return fx.Supply(config.NewApplicationConfig(config.MockConfigForTest(t)))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録した start と stop が、app の起動と停止で 1 回ずつ呼ばれる", func(t *testing.T) {
			t.Parallel()

			var started, stopped int

			app := fx.New(
				Module(),
				appConfig(t),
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
				appConfig(t),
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
	})
}
