package observability

import (
	"net/url"
	"testing"

	"go-boilerplate/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func otlpSettings(t *testing.T, exporter, protocol, endpoint string) (*config.ObservabilityConfig, *config.EndpointConfig) {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Observability.TracesExporter = exporter
		in.Observability.OTLPProtocol = protocol
		in.Endpoint.OTLP = endpoint
	})

	return config.NewObservabilityConfig(cfg), config.NewEndpointConfig(cfg)
}

func resolvedEndpoint(t *testing.T, exporter, protocol, endpoint string) string {
	t.Helper()

	got, err := tracesSignal.endpoint(otlpSettings(t, exporter, protocol, endpoint))
	require.NoError(t, err)

	return got
}

func endpointError(t *testing.T, exporter, protocol, endpoint string) error {
	t.Helper()

	got, err := tracesSignal.endpoint(otlpSettings(t, exporter, protocol, endpoint))
	require.Error(t, err)
	assert.Empty(t, got)

	return err
}

func Test_otlpSignal_endpoint(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpではパスの無いURLへ信号のパスを足す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4318/v1/traces", resolvedEndpoint(t, "otlp", protocolHTTP, "http://collector:4318"))
		})

		t.Run("httpでは末尾のスラッシュを重ねない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4318/v1/traces", resolvedEndpoint(t, "otlp", protocolHTTP, "http://collector:4318/"))
		})

		t.Run("httpでは途中のパスを残して信号のパスを足す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "https://gateway/otlp/v1/traces", resolvedEndpoint(t, "otlp", protocolHTTP, "https://gateway/otlp/"))
		})

		t.Run("プロトコルが空ならhttpとして信号のパスを足す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4318/v1/traces", resolvedEndpoint(t, "otlp", "", "http://collector:4318"))
		})

		t.Run("exporterの大文字と小文字は区別しない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4318/v1/traces", resolvedEndpoint(t, "OTLP", protocolHTTP, "http://collector:4318"))
		})

		t.Run("grpcではURLをそのまま使う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4317", resolvedEndpoint(t, "otlp", protocolGRPC, "http://collector:4317"))
		})

		t.Run("grpcでは送信に使わない信号のパスが付いていても受け入れる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://collector:4317/v1/traces", resolvedEndpoint(t, "otlp", protocolGRPC, "http://collector:4317/v1/traces"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("exporterがotlp以外の語なら変数名と認める値を示すエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := endpointError(t, "secret-word", protocolHTTP, "http://collector:4318")

			require.ErrorIs(t, err, errInvalidExporter)
			require.ErrorContains(t, err, "OBS_TRACES_EXPORTER: must be otlp, none, or empty")
			assert.NotContains(t, err.Error(), "secret-word")
		})

		t.Run("exporterの前後の空白は取り除かずエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, " otlp", protocolHTTP, "http://collector:4318"), errInvalidExporter)
		})

		t.Run("未知のプロトコルならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", "http", "http://collector:4318"), errInvalidOTLPProtocol)
		})

		t.Run("httpで送信先が空ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, ""), errInvalidOTLPEndpoint)
		})

		t.Run("grpcで送信先が空ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolGRPC, ""), errInvalidOTLPEndpoint)
		})

		t.Run("URLとして読めない送信先は値を出さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := endpointError(t, "otlp", protocolHTTP, "http://user:hidden@collector:port")

			require.ErrorIs(t, err, errInvalidOTLPEndpoint)
			assert.NotContains(t, err.Error(), "hidden")
		})

		t.Run("httpでスキームの無いホストとポートならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "collector:4318"), errInvalidOTLPEndpoint)
		})

		t.Run("grpcでスキームの無いホストとポートならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolGRPC, "collector:4317"), errInvalidOTLPEndpoint)
		})

		t.Run("grpcでunixソケットの送信先ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolGRPC, "unix:///run/collector.sock"), errInvalidOTLPEndpoint)
		})

		t.Run("httpとhttps以外のスキームならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "ftp://collector:4318"), errInvalidOTLPEndpoint)
		})

		t.Run("ホストの無いURLならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://:4318"), errInvalidOTLPEndpoint)
		})

		t.Run("httpで信号のパスまで書いた送信先は値を出さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := endpointError(t, "otlp", protocolHTTP, "http://user:hidden@collector:4318/v1/traces")

			require.ErrorIs(t, err, errOTLPEndpointHasSignalPath)
			assert.NotContains(t, err.Error(), "hidden")
		})
	})
}

func Test_hasSignalPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tracesのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath(&url.URL{Path: "/v1/traces"}))
		})

		t.Run("途中のパスとスラッシュが付いたmetricsのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath(&url.URL{Path: "/otlp/v1/metrics/"}))
		})

		t.Run("logsのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath(&url.URL{Path: "/v1/logs"}))
		})

		t.Run("信号のパスが途中にあるだけなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasSignalPath(&url.URL{Path: "/v1/traces/otlp"}))
		})

		t.Run("パスが無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasSignalPath(&url.URL{}))
		})
	})
}
