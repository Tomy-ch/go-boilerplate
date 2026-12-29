package module

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	realtimeinfra "go-boilerplate/internal/infrastructure/realtime"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// testFanout は、emulator の endpoint を向いた fan-out の依存を返します（接続はしない）。
func testFanout(t *testing.T) realtimeFanout {
	t.Helper()

	clients, err := realtimeinfra.NewClients(t.Context(), realtimeinfra.ClientConfig{
		Endpoint: "http://localhost:4100", Region: "us-east-1", AccessKeyID: "k", SecretAccessKey: "s",
	})
	require.NoError(t, err)

	return realtimeFanout{clients: clients, topicARN: "arn:aws:sns:us-east-1:000000000000:realtime-test"}
}

func Test_provideRealtimeFanout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("topic の ARN と SNS / SQS の endpoint を設定から写し、SDK は outbound クライアントで呼ぶ", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Realtime.Topic = "arn:aws:sns:us-east-1:000000000000:realtime"
				in.Endpoint.RealtimePubSub = "http://localhost:4100"
			})
			cfg := config.NewRealtimeConfig(mock)
			epCfg := config.NewEndpointConfig(mock)
			outbound := otelhttpclient.NewDisabledOutboundHTTPClient(true)

			f, err := provideRealtimeFanout(cfg, epCfg, outbound)
			require.NoError(t, err)
			assert.Equal(t, "arn:aws:sns:us-east-1:000000000000:realtime", f.topicARN)
			assert.Equal(t, "http://localhost:4100", awssdk.ToString(f.clients.SNS.Options().BaseEndpoint))
			assert.Equal(t, "http://localhost:4100", awssdk.ToString(f.clients.SQS.Options().BaseEndpoint))
			assert.Equal(t, cfg.Region(), f.clients.SNS.Options().Region)
			assert.Same(t, outbound, f.clients.SNS.Options().HTTPClient)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テスト設定は topic の ARN が空なので ErrRealtimeTopicNotConfigured（fail-closed）", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t)
			_, err := provideRealtimeFanout(
				config.NewRealtimeConfig(mock),
				config.NewEndpointConfig(mock),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)
			require.ErrorIs(t, err, ErrRealtimeTopicNotConfigured)
		})
	})
}

func Test_newRealtimeFanout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("topic の ARN と接続設定からクライアントを組み立てる", func(t *testing.T) {
			t.Parallel()

			f, err := newRealtimeFanout(t.Context(), "arn:aws:sns:us-east-1:000000000000:realtime-test", realtimeinfra.ClientConfig{
				Endpoint: "http://localhost:4100", Region: "us-east-1", AccessKeyID: "k", SecretAccessKey: "s",
			})
			require.NoError(t, err)
			assert.Equal(t, "arn:aws:sns:us-east-1:000000000000:realtime-test", f.topicARN)
			assert.NotNil(t, f.clients.SNS)
			assert.NotNil(t, f.clients.SQS)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("topic の ARN が空なら ErrRealtimeTopicNotConfigured", func(t *testing.T) {
			t.Parallel()

			_, err := newRealtimeFanout(t.Context(), "", realtimeinfra.ClientConfig{Region: "us-east-1"})
			require.ErrorIs(t, err, ErrRealtimeTopicNotConfigured)
		})

		t.Run("資格情報が片方だけなら構築に失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newRealtimeFanout(t.Context(), "arn:topic", realtimeinfra.ClientConfig{Region: "us-east-1", AccessKeyID: "k"})
			require.Error(t, err)
		})
	})
}

func Test_provideRevocationNotifier(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, provideRevocationNotifier(testFanout(t), observability.NewNoopTracerFactory(t)))
}

func Test_provideAccessRevoker(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	assert.NotNil(
		t,
		provideAccessRevoker(
			mock_rt.NewMockStreamTicketStore(ctrl),
			mock_rt.NewMockRevocationNotifier(ctrl),
			mock_clock.NewMockClock(ctrl),
			observability.NewNoopTracerFactory(t),
		),
	)
}

func Test_provideInstanceID(t *testing.T) {
	t.Parallel()

	a, err := provideInstanceID()
	require.NoError(t, err)
	b, err := provideInstanceID()
	require.NoError(t, err)

	assert.Regexp(t, `^[0-9a-f-]{36}$`, string(a))
	assert.NotEqual(t, a, b, "起動ごとに別の識別子")
}

func Test_provideInstanceQueueAttributes(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// buildFor は、env の実装が組み立てる属性を返す。
		buildFor := func(t *testing.T, env string) map[string]string {
			t.Helper()

			attrs, err := provideInstanceQueueAttributes(newAppCfgForEnv(t, env), cfg)
			require.NoError(t, err)

			built, err := attrs.Build("arn:q")
			require.NoError(t, err)

			return built
		}

		t.Run("local は timings だけの属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvLocal)
			assert.NotContains(t, built, "Policy")
			assert.Contains(t, built, "VisibilityTimeout")
		})

		t.Run("ci は timings だけの属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvCI)
			assert.NotContains(t, built, "Policy")
			assert.Contains(t, built, "VisibilityTimeout")
		})

		t.Run("test は timings だけの属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvTest)
			assert.NotContains(t, built, "Policy")
			assert.Contains(t, built, "VisibilityTimeout")
		})

		t.Run("dast は timings だけの属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvDast)
			assert.NotContains(t, built, "Policy")
			assert.Contains(t, built, "VisibilityTimeout")
		})

		t.Run("dev は policy を含む全属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvDevelopment)
			assert.Contains(t, built, "Policy")
			assert.Contains(t, built, "SqsManagedSseEnabled")
		})

		t.Run("stg は policy を含む全属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvStaging)
			assert.Contains(t, built, "Policy")
			assert.Contains(t, built, "SqsManagedSseEnabled")
		})

		t.Run("prd は policy を含む全属性", func(t *testing.T) {
			t.Parallel()

			built := buildFor(t, config.EnvProduction)
			assert.Contains(t, built, "Policy")
			assert.Contains(t, built, "SqsManagedSseEnabled")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名指ししない環境は ErrInvalidArgument", func(t *testing.T) {
			t.Parallel()

			_, err := provideInstanceQueueAttributes(newAppCfgForEnv(t, "unknown"), cfg)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})
	})
}

func Test_provideInstanceSubscription(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	assert.NotNil(
		t,
		provideInstanceSubscription(
			testFanout(t),
			cfg,
			realtimeinfra.NewEmulatorQueueAttributes(),
			observability.NewNoopTracerFactory(t),
		),
	)
}
