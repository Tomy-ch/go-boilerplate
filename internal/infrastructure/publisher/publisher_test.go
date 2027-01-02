package publisher

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/queue/sqs" // sample-api:line
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient" // sample-api:line
	boundary "go-boilerplate/internal/usecase/boundary/publisher"
)

// newTestPublisher は、判別子に対応する publish 実装を構築します。
// New の引数はサンプル削除で変わるため、呼び出しをここへ集約してマーカーを 1 箇所に留めます。
func newTestPublisher(
	t *testing.T, cfg config.OutboxConfig, epCfg config.EndpointConfig,
) (boundary.Publisher, error) {
	t.Helper()
	// sample-api:replace-begin
	return New(cfg, epCfg, nil, otelhttpclient.NewDisabledOutboundHTTPClient(true), observability.NewNoopTracerFactory(t))
	// sample-api:replace-with
	// = return New(cfg, epCfg, nil, observability.NewNoopTracerFactory(t))
	// sample-api:replace-end
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判別子が http なら HTTP 実装を返す", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindHTTP
				in.Endpoint.Outbox = "https://example.com/ingest"
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			got, err := newTestPublisher(t, cfg, epCfg)

			require.NoError(t, err)
			assert.IsType(t, &httpPublisher{}, got)
		})

		// sample-api:begin
		t.Run("判別子が sqs なら SQS 実装を返す", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindSQS
				in.Endpoint.Outbox = "https://example.com/ingest"
				in.Outbox.QueueURL = "http://elasticmq:9324/000000000000/gobp-events"
				in.Outbox.QueueRegion = "us-east-1"
				in.Outbox.QueueAccessKeyID = "k"
				in.Outbox.QueueSecretAccessKey = "s"
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			got, err := newTestPublisher(t, cfg, epCfg)

			require.NoError(t, err)
			// SQS 実装は別パッケージの非公開型のため、同型のインスタンスを渡して型を固定する。
			// 「HTTP でない」という消去法だと、分岐が増えたときに取り違えを検知できない。
			assert.IsType(t, sqs.NewPublisher(nil, sqs.PublisherConfig{}, observability.NewNoopTracerFactory(t)), got)
		})

		t.Run("判別子が sqs なら ENDPOINT_OUTBOX を要求しない", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindSQS
				in.Endpoint.Outbox = ""
				in.Outbox.QueueURL = "http://elasticmq:9324/000000000000/gobp-events"
				in.Outbox.QueueRegion = "us-east-1"
				in.Outbox.QueueAccessKeyID = "k"
				in.Outbox.QueueSecretAccessKey = "s"
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			_, err := newTestPublisher(t, cfg, epCfg)

			require.NoError(t, err)
		})
		// sample-api:end
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未知の判別子は起動エラーにする", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.Publisher = "kafka" })
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			_, err := newTestPublisher(t, cfg, epCfg)

			require.ErrorIs(t, err, ErrUnknownKind)
		})

		t.Run("判別子が空でも既定へ流さず起動エラーにする", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.Publisher = "" })
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			_, err := newTestPublisher(t, cfg, epCfg)

			require.ErrorIs(t, err, ErrUnknownKind)
		})

		t.Run("http なのに送信先が未設定なら起動エラーにする", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindHTTP
				in.Endpoint.Outbox = ""
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			_, err := newTestPublisher(t, cfg, epCfg)

			require.ErrorIs(t, err, ErrInvalidEndpoint)
		})

		t.Run("http なのに送信先の URL が http(s) でなければ起動エラーにする", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindHTTP
				in.Endpoint.Outbox = "ftp://example.com/ingest"
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			got, err := newTestPublisher(t, cfg, epCfg)

			require.ErrorIs(t, err, ErrInvalidEndpoint)
			assert.Nil(t, got)
		})

		// sample-api:begin
		t.Run("sqs なのに queue URL が未設定なら起動エラーにする", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.Publisher = KindSQS
				in.Outbox.QueueURL = ""
				in.Outbox.QueueRegion = "us-east-1"
				in.Outbox.QueueAccessKeyID = "k"
				in.Outbox.QueueSecretAccessKey = "s"
			})
			cfg := config.NewOutboxConfig(mock)
			epCfg := config.NewEndpointConfig(mock)

			_, err := newTestPublisher(t, cfg, epCfg)

			require.ErrorIs(t, err, ErrInvalidQueue)
		})
		// sample-api:end
	})
}
