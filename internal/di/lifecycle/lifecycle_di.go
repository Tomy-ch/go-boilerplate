package lifecycle

import (
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
)

// Module は、LifecycleRegistrarを提供するfx.Moduleを返します。
func Module() fx.Option {
	cleanup := &constructionCleanup{}

	return fx.Module("lifecycle.registrar",
		fx.Provide(func(lc fx.Lifecycle, app config.ApplicationConfig) Registrar {
			cleanup.timeout = app.ShutdownTimeout()

			return cleanupRegistrar{Registrar: NewLifecycleRegistrar(lc), cleanup: cleanup}
		}),
		fx.ErrorHook(cleanup),
	)
}
