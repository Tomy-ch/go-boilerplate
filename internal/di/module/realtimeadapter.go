package module

import (
	"context"
	"time"

	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"go.uber.org/fx"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/infrastructure/realtimesecret"
	"go-boilerplate/internal/infrastructure/streamticket"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/xerrors"
)

// ErrIssueRequestTimeoutOutOfRange は、ticket を発行する要求の制限時間が許す範囲に無いことを示すエラーです。
var ErrIssueRequestTimeoutOutOfRange = xerrors.Wrap(
	apperror.ErrInvalidArgument,
	"SERVER_REQUEST_TIMEOUT must be positive and at most "+ucrealtime.MaxIssueRequestTimeout.String()+
		" when stream tickets are issued",
)

// RealtimeAdapterModule は、feature の realtime adapter が要る最小の seam——ticket を発行するまでの
// 経路——を提供する fx.Module です。SSE の受信側は持ちません。realtimeModule() がこの module を
// 合成するので、両方を同じ graph に結線してはいけません。
// 内訳・分割の理由・採番境界の所在は internal/di/module/README.md の Module List を参照。
func RealtimeAdapterModule() fx.Option {
	return fx.Module("realtime_adapter",
		fx.Provide(
			provideRealtimeClient,
			provideStreamTicketStore,
			provideRealtimeSecretGenerator,
			provideTicketIssuer,
		),
	)
}

// provideRealtimeClient は、Realtime Delivery の store が共有する DynamoDB クライアントを組み立てます。
// 資格情報を解決できない場合はエラーを返し、app.Start を失敗させます。
func provideRealtimeClient(
	cfg *config.RealtimeConfig,
	epCfg *config.EndpointConfig,
	outbound *otelhttpclient.OutboundHTTPClient,
) (*awsdynamodb.Client, error) {
	return dynamodbclient.New(context.Background(), dynamodbclient.Config{
		Endpoint:        epCfg.Realtime(),
		Region:          cfg.Region(),
		AccessKeyID:     cfg.AccessKeyID(),
		SecretAccessKey: cfg.SecretAccessKey(),
		HTTPClient:      outbound,
	})
}

func provideStreamTicketStore(
	c *awsdynamodb.Client,
	cfg *config.RealtimeConfig,
	tf observability.TracerFactory,
) rt.StreamTicketStore {
	return streamticket.New(c, cfg.StreamTicketTable(), tf)
}

func provideRealtimeSecretGenerator() rt.SecretGenerator {
	return realtimesecret.New()
}

// provideTicketIssuer は、ticket の発行を組み立てます。要求の制限時間が正でないか
// ucrealtime.MaxIssueRequestTimeout を超える設定では失敗します。
func provideTicketIssuer(
	srvCfg *config.ServerConfig,
	store rt.StreamTicketStore,
	secrets rt.SecretGenerator,
	clk clock.Clock,
	tf observability.TracerFactory,
) (ucrealtime.TicketIssuer, error) {
	if err := validateIssueRequestTimeout(srvCfg.RequestTimeout()); err != nil {
		return nil, err
	}

	return ucrealtime.NewTicketIssuer(store, secrets, clk, tf), nil
}

func validateIssueRequestTimeout(timeout time.Duration) error {
	if timeout <= 0 || timeout > ucrealtime.MaxIssueRequestTimeout {
		return ErrIssueRequestTimeoutOutOfRange
	}

	return nil
}
