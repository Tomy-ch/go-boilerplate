package module

import (
	"go-boilerplate/internal/config"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/controller/stream"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

// provideConnectionRegistry は、この instance が保持する SSE 接続の索引を組み立てます。
// 上限値は typed config から取り、0 以下は Settings 側で既定値へ寄ります。
func provideConnectionRegistry(
	cfg config.RealtimeConfig,
	replayer ucrealtime.Replayer,
	sleeper clock.Sleeper,
	log logging.Logger,
	tf observability.TracerFactory,
	metrics *otelmetrics.RealtimeMetrics,
	health *ucrealtime.Health,
) *stream.Registry {
	return stream.NewRegistry(replayer, sleeper, log, tf, metrics, health, newStreamSettings(cfg))
}

// newStreamSettings は、typed config を Streamer のチューニング値へ写します。
// 2 つとも int なので、取り違えても型では気づけません。写像はここだけに置きます。
func newStreamSettings(cfg config.RealtimeConfig) stream.Settings {
	return stream.Settings{
		MaxConnections:    cfg.MaxConnections(),
		ReplayConcurrency: cfg.ReplayConcurrency(),
	}
}

// provideStreamer / provideWaker / provideRevoker は、同じ registry を 3 つの受け口として graph へ出します。
// drain の参加者（provideRealtimeStreamDrainer）も同じ値です。1 つの値で足りる理由は
// internal/controller/stream/README.md「Runtime: what one connection does after commit」。
func provideStreamer(registry *stream.Registry) stream.Streamer { return registry }

func provideWaker(registry *stream.Registry) ctrlrealtime.Waker { return registry }

func provideRevoker(registry *stream.Registry) ctrlrealtime.Revoker { return registry }

func provideRevocationChecker(tickets rt.StreamTicketStore, tf observability.TracerFactory) ucrealtime.RevocationChecker {
	return ucrealtime.NewRevocationChecker(tickets, tf)
}

func provideRevocationReconciler(
	registry *stream.Registry, checker ucrealtime.RevocationChecker,
) ctrlrealtime.RevocationReconciler {
	return stream.NewRevocationReconciler(registry, checker)
}

// provideRealtimeStreamDrainer は、HTTP shutdown より前に SSE 接続を閉じ切る [hook.Drainer] を返します。
func provideRealtimeStreamDrainer(registry *stream.Registry) hook.Drainer {
	return hook.Drainer{Name: realtimeParticipantName + "-stream", Drain: registry.Drain}
}
