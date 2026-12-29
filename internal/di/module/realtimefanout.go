package module

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	realtimeinfra "go-boilerplate/internal/infrastructure/realtime"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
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
