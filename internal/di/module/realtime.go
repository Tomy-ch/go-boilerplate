package module

import (
	"go.uber.org/fx"

	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/controller/stream"
	"go-boilerplate/internal/di/server/hook"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/internal/usecase/healthcheck"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

const (
	// realtimeParticipantName は、serve lifecycle のログに載せる Realtime Delivery の参加者名です。
	// /ready に出る依存名と同じ値を使います（同じ subsystem を 2 つの名前で呼ばないため）。
	realtimeParticipantName = ucrealtime.SubsystemName
)

// ServeRealtimeModule は、Realtime Delivery の受信側 runtime を serve profile へ結線する入口です。
// 呼び出しは feature の realtime adapter と同じ sample-api マーカー行にだけ載せます
// （adapter と一緒に消える理由は internal/di/module/README.md「Module List」ServeRealtimeModule()）。
//
// RealtimeAdapterModule() は realtimeModule() が合成するので、両方を同じ graph へ結線してはいけません。
func ServeRealtimeModule() fx.Option {
	return realtimeModule()
}

// realtimeModule は、Realtime Delivery の store・機構側 usecase・fan-out・SSE の stream handler・serve lifecycle の
// 参加者を提供する fx.Module です。InfrastructureModule() には束ねず serve profile にだけ配線します
// （内訳は internal/di/module/README.md「Design Policy」、配線条件は docs/design/realtime-delivery.md §1）。
// registry を複数の受け口へ出す配線は provideStreamer を参照。
func realtimeModule() fx.Option {
	return fx.Module("realtime",
		RealtimeAdapterModule(),
		fx.Provide(
			otelmetrics.NewRealtimeMetrics,
			provideEventLogStore,
			provideInstanceLeaseStore,
			provideCursorValidator,
			provideReplayer,
			provideRealtimeHealth,
			provideFanoutObserver,
			fx.Annotate(provideRealtimeReadinessProbe, fx.ResultTags(`group:"`+readinessProbeGroup+`"`)),
			provideConnectionRegistry,
			provideStreamer,
			provideWaker,
			provideRevoker,
			provideRevocationChecker,
			provideRevocationReconciler,
			provideTicketVerifier,
			fx.Annotate(provideStreamTicketScheme, fx.ResultTags(`group:"`+oapiauth.SchemeGroup+`"`)),
			provideRealtimeFanout,
			provideRevocationNotifier,
			provideAccessRevoker,
			provideInstanceID,
			provideInstanceQueueAttributes,
			provideInstanceSubscription,
			provideLeaseKeeper,
			provideRealtimeReprovisioner,
			provideRealtimeConsumer,
			provideRealtimeHeartbeat,
			fx.Annotate(provideRealtimeStartupProbe, fx.ResultTags(`group:"`+hook.StartupGroup+`"`)),
			fx.Annotate(provideRealtimeProvisioner, fx.ResultTags(`group:"`+hook.ProvisionerGroup+`"`)),
			fx.Annotate(provideRealtimeConsumerRunner, fx.ResultTags(`group:"`+hook.RunnerGroup+`"`)),
			fx.Annotate(provideRealtimeHeartbeatRunner, fx.ResultTags(`group:"`+hook.RunnerGroup+`"`)),
			fx.Annotate(provideRealtimeStreamDrainer, fx.ResultTags(`group:"`+hook.DrainerGroup+`"`)),
		),
		fx.Invoke(
			stream.BindHandler,
		),
	)
}

// provideRealtimeHealth は、Realtime Delivery の縮退を答える値を組み立てます。
// 起動時の probe（provideRealtimeStartupProbe）・/ready の readiness（provideRealtimeReadinessProbe）・
// consumer engine の受信可否（provideFanoutObserver）・新規接続の可否（provideConnectionRegistry）が
// すべてこの 1 つの値を見るので、「到達できる」の意味が起動時と稼働中でずれません。
func provideRealtimeHealth(log rt.EventLogStore) *ucrealtime.Health {
	return ucrealtime.NewHealth(log)
}

// provideFanoutObserver は、provideRealtimeHealth の Health を consumer engine の受け口として graph へ出します。
func provideFanoutObserver(health *ucrealtime.Health) ctrlrealtime.FanoutObserver { return health }

// provideRealtimeReadinessProbe は、provideRealtimeHealth の Health を /ready の依存一覧へ加えます
// （healthcheck 側が Realtime を知らない理由は internal/usecase/healthcheck/README.md「Degradable dependencies」）。
func provideRealtimeReadinessProbe(health *ucrealtime.Health) healthcheck.Probe {
	return healthcheck.Probe{Name: ucrealtime.SubsystemName, Check: health.Check}
}
