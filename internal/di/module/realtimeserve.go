package module

import (
	"context"

	"go.uber.org/fx"

	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/xerrors"
)

type realtimeConsumerIn struct {
	fx.In

	Sub         rt.InstanceSubscription
	Reprovision ctrlrealtime.Reprovisioner
	Fanout      ctrlrealtime.FanoutObserver
	Wakeups     ctrlrealtime.Waker
	Revocations ctrlrealtime.Revoker
	Reconciler  ctrlrealtime.RevocationReconciler
	Sleeper     clock.Sleeper
	Logging     logging.Logger
	Tracer      observability.TracerFactory
	Metrics     *otelmetrics.RealtimeMetrics
}

func provideLeaseKeeper(
	store rt.InstanceLeaseStore,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.LeaseKeeper {
	return ucrealtime.NewLeaseKeeper(store, clk, tf)
}

func provideRealtimeConsumer(in realtimeConsumerIn) *ctrlrealtime.Engine {
	return ctrlrealtime.NewEngine(ctrlrealtime.EngineDeps{
		Sub:         in.Sub,
		Reprovision: in.Reprovision,
		Fanout:      in.Fanout,
		Wakeups:     in.Wakeups,
		Revocations: in.Revocations,
		Reconciler:  in.Reconciler,
		Sleeper:     in.Sleeper,
		Logging:     in.Logging,
		Tracer:      in.Tracer,
		Metrics:     in.Metrics,
	}, ctrlrealtime.Settings{})
}

// provideRealtimeReprovisioner は、消えた受信先の作り直しを、起動時の participant（provideRealtimeProvisioner）と
// 同じ順序（lease → 受信先）で合成します（順序の根拠は docs/design/realtime-delivery.md §2.5）。
func provideRealtimeReprovisioner(
	sub rt.InstanceSubscription,
	keeper ucrealtime.LeaseKeeper,
	id rt.InstanceID,
) ctrlrealtime.Reprovisioner {
	return ctrlrealtime.ReprovisionFunc(func(ctx context.Context) error {
		if err := keeper.Beat(ctx, id); err != nil {
			return err
		}

		return sub.Provision(ctx, id)
	})
}

func provideRealtimeHeartbeat(
	keeper ucrealtime.LeaseKeeper,
	id rt.InstanceID,
	sleeper clock.Sleeper,
	log logging.Logger,
	tf observability.TracerFactory,
	metrics *otelmetrics.RealtimeMetrics,
) *ctrlrealtime.Heartbeat {
	return ctrlrealtime.NewHeartbeat(keeper, id, sleeper, log, tf, metrics)
}

// provideRealtimeStartupProbe は、HTTP を listen する前に依存へ到達できることを確かめる
// [hook.StartupProbe] を返します。判定は provideRealtimeHealth の Health を共有します。
func provideRealtimeStartupProbe(health *ucrealtime.Health) hook.StartupProbe {
	return hook.StartupProbe{Name: realtimeParticipantName, Probe: health.Check}
}

// provideRealtimeProvisioner は、lease の記録と instance の受信先を 1 つの参加者に合成し、
// 起動は lease → 受信先、片付けは 受信先 → lease の順に固定します
// （fx の value group は順序を保証しない。順序そのものの根拠は docs/design/realtime-delivery.md §2.5）。
func provideRealtimeProvisioner(
	sub rt.InstanceSubscription,
	keeper ucrealtime.LeaseKeeper,
	id rt.InstanceID,
) hook.Provisioner {
	return hook.Provisioner{
		Name: realtimeParticipantName,
		Provision: func(ctx context.Context) error {
			if err := keeper.Beat(ctx, id); err != nil {
				return err
			}

			if err := sub.Provision(ctx, id); err != nil {
				if terr := sub.Teardown(ctx); terr != nil {
					return xerrors.Join(err, terr) // 受信先が残ったので lease は残す
				}

				return xerrors.Join(err, keeper.Release(ctx, id))
			}

			return nil
		},
		Teardown: func(ctx context.Context) error {
			if err := sub.Teardown(ctx); err != nil {
				return err // 受信先が残ったので lease は残す
			}

			return keeper.Release(ctx, id)
		},
	}
}

func provideRealtimeConsumerRunner(engine *ctrlrealtime.Engine) hook.Runner {
	return hook.Runner{Name: realtimeParticipantName + "-consumer", Runner: lifecycle.SupervisedRunner{
		Body: func(ctx context.Context) { _ = engine.Run(ctx) },
	}}
}

func provideRealtimeHeartbeatRunner(heartbeat *ctrlrealtime.Heartbeat) hook.Runner {
	return hook.Runner{Name: realtimeParticipantName + "-heartbeat", Runner: lifecycle.SupervisedRunner{
		Body: func(ctx context.Context) { _ = heartbeat.Run(ctx) },
	}}
}
