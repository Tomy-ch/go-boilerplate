package module

import (
	"context"

	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"go.uber.org/fx"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/controller/stream"
	streamauth "go-boilerplate/internal/controller/stream/auth"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/infrastructure/eventlog"
	"go-boilerplate/internal/infrastructure/instancelease"
	realtimeinfra "go-boilerplate/internal/infrastructure/realtime"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/internal/usecase/healthcheck"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

const (
	// realtimeParticipantName は、serve lifecycle のログに載せる Realtime Delivery の参加者名です。
	// /ready に出る依存名と同じ値を使います（同じ subsystem を 2 つの名前で呼ばないため）。
	realtimeParticipantName = ucrealtime.SubsystemName
)

// ErrRealtimeTopicNotConfigured は、fan-out を配線したのに REALTIME_TOPIC が空であることを示すエラーです。
var ErrRealtimeTopicNotConfigured = xerrors.Wrap(
	apperror.ErrInvalidArgument,
	"REALTIME_TOPIC must be set when the realtime fan-out is wired",
)

// realtimeFanout は、fan-out の publish 側と受信側が共有する SNS / SQS クライアントと topic です。
type realtimeFanout struct {
	clients  realtimeinfra.Clients
	topicARN string
}

type realtimeConsumerIn struct {
	fx.In

	Sub         rt.InstanceSubscription
	Reprovision ctrlrealtime.Reprovisioner
	Fanout      ctrlrealtime.FanoutObserver
	Wakeups     ctrlrealtime.Waker
	Revocations ctrlrealtime.Revoker
	Reconciler  ctrlrealtime.RevocationReconciler
	Clock       clock.Clock
	Sleeper     clock.Sleeper
	Logging     logging.Logger
	Tracer      observability.TracerFactory
	Metrics     *otelmetrics.RealtimeMetrics
}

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

// provideRealtimeFanout は、fan-out のクライアントを組み立てます。topic の ARN が空なら起動を失敗させます
// （publish 先の無い fan-out を黙って起動させない。ENDPOINT_OUTBOX と同じ扱い）。
func provideRealtimeFanout(
	cfg config.RealtimeConfig,
	epCfg config.EndpointConfig,
	outbound *otelhttpclient.OutboundHTTPClient,
) (realtimeFanout, error) {
	return newRealtimeFanout(context.Background(), cfg.Topic(), realtimeinfra.ClientConfig{
		Endpoint:        epCfg.RealtimePubSub(),
		Region:          cfg.Region(),
		AccessKeyID:     cfg.AccessKeyID(),
		SecretAccessKey: cfg.SecretAccessKey(),
		HTTPClient:      outbound,
	})
}

func newRealtimeFanout(ctx context.Context, topicARN string, cc realtimeinfra.ClientConfig) (realtimeFanout, error) {
	if topicARN == "" {
		return realtimeFanout{}, ErrRealtimeTopicNotConfigured
	}

	clients, err := realtimeinfra.NewClients(ctx, cc)
	if err != nil {
		return realtimeFanout{}, err
	}

	return realtimeFanout{clients: clients, topicARN: topicARN}, nil
}

func provideRevocationNotifier(f realtimeFanout, tf observability.TracerFactory) rt.RevocationNotifier {
	return realtimeinfra.NewRevocationNotifier(f.clients, f.topicARN, tf)
}

func provideAccessRevoker(
	tickets rt.StreamTicketStore,
	notifier rt.RevocationNotifier,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.AccessRevoker {
	return ucrealtime.NewAccessRevoker(tickets, notifier, clk, tf)
}

// provideInstanceID は、この process の serve instance の識別子を起動ごとに採番します。
// 再起動をまたいで安定な値（hostname など）から導いてはいけません（docs/design/realtime-delivery.md §2.5）。
func provideInstanceID() (rt.InstanceID, error) {
	id, err := uuid.New()
	if err != nil {
		return "", xerrors.Wrap(err, "generate realtime instance id")
	}

	return rt.InstanceID(id.String()), nil
}

// provideInstanceQueueAttributes は、instance queue に設定する属性の組み立て手を環境で選びます。
// emulator（GoAWS）が受け付けない属性と、どの環境がどちらの実装を使うかは
// internal/infrastructure/realtime/README.md「Emulator compatibility」を参照。
func provideInstanceQueueAttributes(
	appCfg config.ApplicationConfig,
	cfg config.RealtimeConfig,
) (realtimeinfra.AttributesBuilder, error) {
	switch env := appCfg.Env(); env {
	case config.EnvLocal, config.EnvCI, config.EnvTest, config.EnvDast:
		return realtimeinfra.NewEmulatorQueueAttributes(), nil
	case config.EnvDevelopment, config.EnvStaging, config.EnvProduction:
		return realtimeinfra.NewQueueAttributes(realtimeinfra.QueueAttributesInput{TopicARN: cfg.Topic(), DLQARN: cfg.DLQ()}), nil
	default:
		return nil, xerrors.Wrap(apperror.ErrInvalidArgument, "no instance queue attribute policy for env "+env)
	}
}

func provideInstanceSubscription(
	f realtimeFanout, cfg config.RealtimeConfig, attrs realtimeinfra.AttributesBuilder, tf observability.TracerFactory,
) rt.InstanceSubscription {
	return realtimeinfra.NewInstanceSubscription(
		f.clients, realtimeinfra.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: cfg.QueuePrefix()}, attrs, tf,
	)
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
		Clock:       in.Clock,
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

func provideEventLogStore(
	c *awsdynamodb.Client,
	cfg config.RealtimeConfig,
	tf observability.TracerFactory,
) rt.EventLogStore {
	return eventlog.New(c, cfg.EventLogTable(), tf)
}

func provideInstanceLeaseStore(
	c *awsdynamodb.Client,
	cfg config.RealtimeConfig,
	tf observability.TracerFactory,
) rt.InstanceLeaseStore {
	return instancelease.New(c, cfg.InstanceLeaseTable(), tf)
}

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

// provideReplayer は、接続が cursor より後ろを読むための Replayer を組み立てます。
func provideReplayer(log rt.EventLogStore, tf observability.TracerFactory) ucrealtime.Replayer {
	return ucrealtime.NewReplayer(log, tf)
}

func provideCursorValidator(
	log rt.EventLogStore,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.CursorValidator {
	return ucrealtime.NewCursorValidator(log, clk, tf)
}

func provideTicketVerifier(
	store rt.StreamTicketStore,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.TicketVerifier {
	return ucrealtime.NewTicketVerifier(store, clk, tf)
}

// provideStreamTicketScheme は、query の stream ticket を検証する認証器を oapi/auth の scheme group へ出します。
func provideStreamTicketScheme(verifier ucrealtime.TicketVerifier) oapiauth.SchemeAuthenticator {
	return streamauth.New(verifier)
}
