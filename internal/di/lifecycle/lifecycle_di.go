package lifecycle

import (
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
)

// Module は、LifecycleRegistrarを提供するfx.Moduleを返します。
// 登録された停止関数を覚えるので、返す Option は 1 つの app にだけ使います。
func Module() fx.Option {
	cleanup := &constructionCleanup{}

	return fx.Module("lifecycle.registrar",
		fx.Provide(func(lc fx.Lifecycle, app config.ApplicationConfig, log logging.Logger) Registrar {
			cleanup.timeout, cleanup.log = min(maxConstructionCleanupTime, app.ShutdownTimeout()), log

			return cleanupRegistrar{Registrar: NewLifecycleRegistrar(lc), cleanup: cleanup}
		}),
		fx.ErrorHook(cleanup),
	)
}
