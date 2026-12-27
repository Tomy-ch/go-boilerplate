package publisher_test

import (
	"context"
	"net"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	mock_httpclient "go-boilerplate/internal/infrastructure/httpclient/mock"
	"go-boilerplate/internal/infrastructure/publisher"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	pubbndry "go-boilerplate/internal/usecase/boundary/publisher"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// spacedAuthorization は、前後空白付きの機微ヘッダ名です。map リテラルのキーに空白を書くと
// gocritic が誤記として弾くため、定数を経由して与えます。
const spacedAuthorization = " Authorization"

const testEndpoint = "https://receiver.example.com/events"

func TestNewHTTP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Endpoint_Client_TracerFactory から Publisher を生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)

			p := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t))

			assert.NotNil(t, p)
		})
	})
}

func Test_httpPublisher_Publish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("POST し 2xx で nil を返す。Idempotency-Key/Content-Type/headers を設定し retry は無効", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			msgID := uuidtestkit.NewTestFromSalt(t, "msg")

			client.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, req *httpclient.Request) (*httpclient.Response, error) {
					assert.Equal(t, httpclient.MethodPost(), req.Method())
					assert.Equal(t, testEndpoint, req.URL())
					assert.Equal(t, msgID.String(), req.IdempotencyKey())
					assert.False(t, req.AllowRetry())
					assert.Equal(t, []byte(`{"v":1}`), req.Body())
					assert.Equal(t, []string{"application/json"}, req.Header()["Content-Type"])
					assert.Equal(t, []string{"00-x"}, req.Header()["traceparent"])
					return &httpclient.Response{StatusCode: 200}, nil
				},
			)

			err := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: msgID,
					EventType: "e.v1",
					Payload:   []byte(`{"v":1}`),
					Headers:   map[string]string{"traceparent": "00-x"},
				})

			require.NoError(t, err)
		})

		t.Run("機微ヘッダ(Authorization/Cookie等)は前後空白付きでも egress で落とし通常ヘッダは伝搬する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			msgID := uuidtestkit.NewTestFromSalt(t, "msg")

			client.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, req *httpclient.Request) (*httpclient.Response, error) {
					assert.NotContains(t, req.Header(), "Authorization")
					assert.NotContains(t, req.Header(), "authorization")
					assert.NotContains(t, req.Header(), "Cookie")
					assert.NotContains(t, req.Header(), "Proxy-Authorization")
					assert.NotContains(t, req.Header(), "Set-Cookie")
					assert.NotContains(t, req.Header(), spacedAuthorization)
					assert.Equal(t, []string{"00-x"}, req.Header()["traceparent"])
					return &httpclient.Response{StatusCode: 200}, nil
				},
			)

			headers := map[string]string{
				"traceparent":         "00-x",
				"Authorization":       "Bearer secret",
				"Cookie":              "session=abc",
				"Proxy-Authorization": "Basic zzz",
				"Set-Cookie":          "a=b",
			}
			headers[spacedAuthorization] = "Bearer secret"

			err := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: msgID,
					EventType: "e.v1",
					Payload:   []byte(`{"v":1}`),
					Headers:   headers,
				})

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("client のエラー（非 2xx / transport 失敗）を伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			wantErr := xerrors.New("unavailable")

			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, wantErr)

			err := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
					EventType: "e.v1",
					Payload:   []byte(`{}`),
				})

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("受信側が拒否した応答は恒久失敗として分類して返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)

			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 400}, apperror.ErrInvalidArgument)

			err := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
					EventType: "e.v1",
					Payload:   []byte(`{}`),
				})

			require.ErrorIs(t, err, apperror.ErrPermanent)
		})

		t.Run("受信側の一時障害は一時失敗として分類して返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)

			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 503}, apperror.ErrUnavailable)

			err := publisher.NewHTTP(publisher.Endpoint(testEndpoint), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
					EventType: "e.v1",
					Payload:   []byte(`{}`),
				})

			require.ErrorIs(t, err, apperror.ErrRetryable)
		})

		t.Run("接続先の検査が拒否した配送は一時失敗として分類して返す", func(t *testing.T) {
			t.Parallel()

			profile := publisher.NewDownstreamProfile()
			client := httpclient.New(
				otelhttpclient.NewGuardedHTTPClientTransport(t),
				clocktestkit.NewNoopSleeper(t),
				system.NewClock(),
				httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{profile.Name: profile.Profile}),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)

			err := publisher.NewHTTP(publisher.Endpoint("http://127.0.0.1:1/events"), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
					EventType: "e.v1",
					Payload:   []byte(`{}`),
				})

			require.ErrorIs(t, err, apperror.ErrRetryable)
			require.ErrorIs(t, err, httpclient.ErrDestinationBlocked)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrPermanent)
		})

		t.Run("応答が上限を超えた配送は、ErrUnavailable のまま恒久失敗として分類して返す", func(t *testing.T) {
			t.Parallel()

			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				if conn.SetDeadline(time.Now().Add(10*time.Second)) != nil {
					return
				}
				_, _ = conn.Read(make([]byte, 4096))
				_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 13\r\n\r\ntoo long body"))
				_, _ = conn.Read(make([]byte, 1))
			}()
			profile := publisher.NewDownstreamProfile()
			profile.Profile.MaxResponseBytes = 1
			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				clocktestkit.NewNoopSleeper(t),
				system.NewClock(),
				httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{profile.Name: profile.Profile}),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)

			err = publisher.NewHTTP(publisher.Endpoint("http://"+ln.Addr().String()), client, observability.NewNoopTracerFactory(t)).
				Publish(context.Background(), pubbndry.Message{
					MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
					EventType: "e.v1",
					Payload:   []byte(`{}`),
				})

			require.ErrorIs(t, err, apperror.ErrPermanent)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrRetryable)
		})
	})
}

func TestNewDownstreamProfile(t *testing.T) {
	t.Parallel()

	p := publisher.NewDownstreamProfile()

	// relay の poll ループが retry 本体のため transport retry は無効（MaxAttempts=1）。
	assert.Equal(t, 1, p.Profile.MaxAttempts)
	// traceparent は headers で明示伝搬するため自動 inject は抑止する。
	assert.False(t, p.Profile.PropagateTrace)
	// 送信先は外部エンドポイントのため private/loopback 宛ては拒否する。
	assert.False(t, p.Profile.AllowPrivateNetwork)
	assert.Equal(t, httpclient.Downstream("outbox"), p.Name)
}

func TestRequiredDownstream(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox downstream を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, httpclient.Downstream("outbox"), publisher.RequiredDownstream())
		})

		t.Run("NewDownstreamProfile が登録する profile 名と一致する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, publisher.NewDownstreamProfile().Name, publisher.RequiredDownstream())
		})
	})
}
