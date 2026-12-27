package hook

import (
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/observability/provider"
)

// RegisterObservabilityShutdownHooks は、アプリケーションのシャットダウン時に
// TracerProvider / MeterProvider / LoggerProvider を Shutdown するためのフックを登録します。
func RegisterObservabilityShutdownHooks(reg lifecycle.Registrar, shutdowner provider.ProviderShutdowner) {
	reg.RegisterStop(shutdowner.Shutdown)
}
