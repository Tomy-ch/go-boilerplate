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

		t.Run("httpではエスケープされたスラッシュを区切りとみなさずに残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://gateway/v1%2Ftraces/v1/traces", resolvedEndpoint(t, "otlp", protocolHTTP, "http://gateway/v1%2Ftraces"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("exporterがotlp以外の語なら変数名と認める値を示すエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := endpointError(t, "secret-word", protocolHTTP, "http://collector:4318")

			require.ErrorIs(t, err, errInvalidExporter)
			require.ErrorContains(t, err, "OBS_TRACES_EXPORTER: must be otlp, none, or empty "+
				"(the backend product is chosen in the OpenTelemetry Collector)")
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

		t.Run("httpで信号のパスまで書いた送信先ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/v1/traces"), errOTLPEndpointHasSignalPath)
		})

		t.Run("httpで重なったスラッシュを整えると信号のパスになる送信先ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/v1//traces"), errOTLPEndpointHasSignalPath)
		})

		t.Run("httpでドットの区間を整えると信号のパスになる送信先ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/v1/metrics/x/.."), errOTLPEndpointHasSignalPath)
		})

		t.Run("ポートが範囲の外ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolGRPC, "http://collector:65536"), errInvalidOTLPEndpoint)
		})

		t.Run("exporterの後ろの空白は取り除かずエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp ", protocolHTTP, "http://collector:4318"), errInvalidExporter)
		})

		t.Run("noneの前の空白は取り除かずエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, " none", protocolHTTP, "http://collector:4318"), errInvalidExporter)
		})

		t.Run("送信先にユーザー情報があれば値を出さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := endpointError(t, "otlp", protocolHTTP, "http://user:hidden@collector:4318/otlp")

			require.ErrorIs(t, err, errOTLPEndpointHasUnsentParts)
			require.ErrorContains(t, err, "authentication belongs in the OpenTelemetry Collector")
			assert.NotContains(t, err.Error(), "hidden")
		})

		t.Run("送信先にクエリがあればエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/otlp?tenant=a"), errOTLPEndpointHasUnsentParts)
		})

		t.Run("送信先にフラグメントがあればエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/otlp#a"), errOTLPEndpointHasUnsentParts)
		})

		t.Run("grpcでも送信先にクエリがあればエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolGRPC, "http://collector:4317?tenant=a"), errOTLPEndpointHasUnsentParts)
		})

		t.Run("送信先に空のクエリがあればエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/otlp?"), errOTLPEndpointHasUnsentParts)
		})

		t.Run("送信先に空のフラグメントがあればエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://collector:4318/otlp#"), errOTLPEndpointHasUnsentParts)
		})

		t.Run("ポートが空でもユーザー情報があれば認証の置き場所を示すエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, endpointError(t, "otlp", protocolHTTP, "http://user@collector:/otlp"), errOTLPEndpointHasUnsentParts)
		})
	})
}

func signalSettings(t *testing.T, traces, metrics, logs string) (*config.ObservabilityConfig, *config.EndpointConfig) {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Observability.TracesExporter = traces
		in.Observability.MetricsExporter = metrics
		in.Observability.LogsExporter = logs
		in.Endpoint.OTLP = "http://collector:4318"
	})

	return config.NewObservabilityConfig(cfg), config.NewEndpointConfig(cfg)
}

func Test_validateOTLP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な信号がどれも送出できるならnilを返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateOTLP(signalSettings(t, "otlp", "otlp", "otlp")))
		})

		t.Run("無効な信号は検査しない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateOTLP(signalSettings(t, "otlp", "none", "")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tracesだけが誤記でもその変数名のエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, validateOTLP(signalSettings(t, "console", "otlp", "otlp")), "OBS_TRACES_EXPORTER")
		})

		t.Run("metricsだけが誤記でもその変数名のエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, validateOTLP(signalSettings(t, "otlp", "console", "otlp")), "OBS_METRICS_EXPORTER")
		})

		t.Run("logsだけが誤記でもその変数名のエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, validateOTLP(signalSettings(t, "otlp", "otlp", "console")), "OBS_LOGS_EXPORTER")
		})
	})
}

func parsedURL(t *testing.T, raw string) *url.URL {
	t.Helper()

	u, err := url.Parse(raw)
	require.NoError(t, err)

	return u
}

func Test_isHTTPBase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpでホストだけなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isHTTPBase(parsedURL(t, "http://collector")))
		})

		t.Run("httpsでIPv6とポートなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isHTTPBase(parsedURL(t, "https://[::1]:4318")))
		})

		t.Run("ポートが下限なら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isHTTPBase(parsedURL(t, "http://collector:1")))
		})

		t.Run("ポートが上限なら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isHTTPBase(parsedURL(t, "http://collector:65535")))
		})

		t.Run("ポートが0なら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isHTTPBase(parsedURL(t, "http://collector:0")))
		})

		t.Run("ポートが上限を超えるなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isHTTPBase(parsedURL(t, "http://collector:65536")))
		})

		t.Run("ほかのスキームなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isHTTPBase(parsedURL(t, "unix:///run/collector.sock")))
		})

		t.Run("ホストが無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isHTTPBase(parsedURL(t, "http://:4318")))
		})

		t.Run("コロンの後のポートが空なら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isHTTPBase(parsedURL(t, "http://collector:")))
		})
	})
}

func Test_hasSignalPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tracesのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath("/v1/traces"))
		})

		t.Run("途中のパスとスラッシュが付いたmetricsのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath("/otlp/v1/metrics/"))
		})

		t.Run("logsのパスで終わるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath("/v1/logs"))
		})

		t.Run("信号のパスが途中にあるだけなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasSignalPath("/v1/traces/otlp"))
		})

		t.Run("パスが無いなら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasSignalPath(""))
		})

		t.Run("エスケープした文字を戻すと信号のパスになるなら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSignalPath("/v1/%74races"))
		})

		t.Run("エスケープしたスラッシュは区切りとみなさず偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasSignalPath("/v1%2Ftraces"))
		})
	})
}
