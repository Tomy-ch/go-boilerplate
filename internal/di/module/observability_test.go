package module

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	"go-boilerplate/internal/di/server/extension/instrumentation"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/system"
)

// serviceNameAttribute は、OTLP の protobuf に現れる service.name=TestApp の Resource 属性です。
const serviceNameAttribute = "service.name\x12\x09\x0a\x07TestApp"

// signalSwitches は、信号ごとの exporter の設定値です。空文字列は無効を表します。
type signalSwitches struct {
	traces  string
	metrics string
	logs    string
}

// signalOutcome は、信号の設定の組ごとに外から見える結果です。
type signalOutcome struct {
	// paths は、アプリ名の Resource を付けた送信が届いたパスです。
	paths []string
	// http は、HTTP のミドルウェアを通った直後の span の状態です。
	http testkit.SpanState
	// usecase は、その中で始めた usecase の span の状態です。
	usecase testkit.SpanState
	// correlated は、標準出力のログが usecase の span の ID を持つかを表します。
	correlated bool
}

func startObservability(t *testing.T, sw signalSwitches, endpoint string, populate ...any) func(context.Context) error {
	t.Helper()

	// アプリ名が環境変数の名前より優先されることと、圧縮しない本文での照合を、実行環境によらず成り立たせる。
	t.Setenv("OTEL_SERVICE_NAME", "from-env")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "none")

	testkit.PreserveGlobalProviders(t)
	registerer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = registerer })

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Observability.TracesExporter = sw.traces
		in.Observability.MetricsExporter = sw.metrics
		in.Observability.LogsExporter = sw.logs
		in.Observability.OTLPProtocol = "http/protobuf"
		in.Endpoint.OTLP = endpoint
	})
	obsCfg := config.NewObservabilityConfig(cfg)
	epCfg := config.NewEndpointConfig(cfg)

	app := fx.New(
		lifecycle.Module(),
		ObservabilityModule(),
		fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
		fx.Supply(obsCfg, epCfg, config.NewApplicationConfig(cfg)),
		fx.Provide(system.NewBuildInfo),
		fx.Populate(populate...),
		fx.NopLogger,
	)
	require.NoError(t, app.Start(context.Background()))
	t.Cleanup(func() { _ = app.Stop(context.Background()) })

	return app.Stop
}

// correlatedWith は、相関 ID の組を検証し、trace_id キーの有無を返します。
func correlatedWith(t *testing.T, line, traceID, spanID string) bool {
	t.Helper()

	var entry map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &entry))
	if _, ok := entry["trace_id"]; !ok {
		assert.NotContains(t, entry, "span_id")

		return false
	}
	assert.Equal(t, traceID, entry["trace_id"])
	assert.Equal(t, spanID, entry["span_id"])

	return true
}

// observeSignals は、HTTP と usecase の span の状態、ログの相関、停止後の OTLP 受信結果を返します。
func observeSignals(t *testing.T, sw signalSwitches) signalOutcome {
	t.Helper()

	var (
		tf      observability.TracerFactory
		core    logging.LogCore
		extract logging.TraceExtractor
		obsCfg  config.ObservabilityConfig
	)
	receiver := testkit.NewOTLPReceiver(t)
	stop := startObservability(t, sw, receiver.URL(), &tf, &core, &extract, &obsCfg)

	base, out := logging.NewJSONTestLogger(t, logging.LevelInfo(), logging.LevelError(), extract, time.Unix(0, 0))
	log := logging.WithCore(base, core)
	var (
		outcome         signalOutcome
		traceID, spanID string
	)
	e := echo.New()
	e.Use(instrumentation.ObservabilityMiddleware(obsCfg).Middleware.Middleware)
	e.GET("/", func(c *echo.Context) error {
		outcome.http = testkit.SpanStateOf(c.Request().Context())
		ctx, end := tf.Usecase().Start(c.Request().Context())
		defer end()
		outcome.usecase = testkit.SpanStateOf(ctx)
		traceID, spanID = testkit.SpanIDsOf(ctx)
		log.Info(ctx, "signal")

		return c.NoContent(http.StatusNoContent)
	})
	res := httptest.NewRecorder()
	e.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNoContent, res.Code)

	outcome.correlated = correlatedWith(t, out(), traceID, spanID)
	require.NoError(t, stop(context.Background()))
	outcome.paths = receiver.PathsContaining(serviceNameAttribute)
	assert.Equal(t, receiver.Paths(), outcome.paths)

	return outcome
}

// globalHTTPSpanState は、traces を有効にした HTTP のミドルウェアが、global の TracerProvider で始めた span の状態を返します。
func globalHTTPSpanState(t *testing.T) testkit.SpanState {
	t.Helper()

	obsCfg := config.NewObservabilityConfig(config.MockConfigForTest(t, func(in *config.Loader) {
		in.Observability.TracesExporter = "otlp"
	}))
	var state testkit.SpanState
	e := echo.New()
	e.Use(instrumentation.ObservabilityMiddleware(obsCfg).Middleware.Middleware)
	e.GET("/", func(c *echo.Context) error {
		state = testkit.SpanStateOf(c.Request().Context())

		return c.NoContent(http.StatusNoContent)
	})
	res := httptest.NewRecorder()
	e.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNoContent, res.Code)

	return state
}

func TestObservabilityModule_ProvidesTracerFactory(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fx アプリで TracerFactory が提供される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)

			mockReg := mock_lifecycle.NewMockRegistrar(ctrl)
			mockLog := mock_logging.NewMockLogger(ctrl)
			mockLF := mock_logging.NewMockLogFieldBuilder(ctrl)

			// ProviderShutdowner の Shutdown が単一の Stop フックとして登録される。
			mockReg.EXPECT().RegisterStop(gomock.Any()).Times(1)

			// buildinfo.Register はデフォルトレジストリへ登録するため、テスト間の汚染を避ける。
			origReg := prometheus.DefaultRegisterer
			prometheus.DefaultRegisterer = prometheus.NewRegistry()
			t.Cleanup(func() { prometheus.DefaultRegisterer = origReg })

			var tf observability.TracerFactory

			app := fx.New(
				ObservabilityModule(),
				fx.Provide(func() testing.TB { return t }),
				fx.Provide(func() lifecycle.Registrar { return mockReg }),
				fx.Provide(func() logging.Logger { return mockLog }),
				fx.Provide(func() logging.LogFieldBuilder { return mockLF }),
				fx.Provide(func() config.ApplicationConfig {
					return config.NewApplicationConfig(config.MockConfigForTest(t))
				}),
				fx.Provide(func() config.ObservabilityConfig {
					oc := config.NewObservabilityConfig(config.MockConfigForTest(t, func(in *config.Loader) {
						in.Observability.TracesExporter = ""
						in.Observability.MetricsExporter = ""
						in.Observability.LogsExporter = ""
					}))
					return oc
				}),
				fx.Provide(func() config.EndpointConfig {
					return config.NewEndpointConfig(config.MockConfigForTest(t))
				}),
				fx.Provide(system.NewBuildInfo),
				fx.Populate(&tf),
				fx.NopLogger,
			)

			require.NoError(t, app.Start(context.Background()))
			t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })
			assert.NotNil(t, tf)
		})
	})
}

func TestObservabilityModule(t *testing.T) {
	t.Parallel()

	// ObservabilityModule は config / logging / BuildInfo を外から受け取る。
	obsDeps := func(t *testing.T) []fx.Option {
		t.Helper()

		ctrl := gomock.NewController(t)
		mockReg := mock_lifecycle.NewMockRegistrar(ctrl)
		mockLog := mock_logging.NewMockLogger(ctrl)
		mockLF := mock_logging.NewMockLogFieldBuilder(ctrl)

		return []fx.Option{
			fx.Provide(func() testing.TB { return t }),
			fx.Provide(func() lifecycle.Registrar { return mockReg }),
			fx.Provide(func() logging.Logger { return mockLog }),
			fx.Provide(func() logging.LogFieldBuilder { return mockLF }),
			fx.Provide(func() config.ApplicationConfig {
				return config.NewApplicationConfig(config.MockConfigForTest(t))
			}),
			fx.Provide(func() config.ObservabilityConfig {
				return config.NewObservabilityConfig(config.MockConfigForTest(t))
			}),
			fx.Provide(func() config.EndpointConfig {
				return config.NewEndpointConfig(config.MockConfigForTest(t))
			}),
			fx.Provide(system.NewBuildInfo),
			fx.NopLogger,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("logging が要求する LogCore と TraceExtractor の seam を提供する", func(t *testing.T) {
			t.Parallel()

			var (
				core    logging.LogCore
				extract logging.TraceExtractor
			)

			opts := append(obsDeps(t), ObservabilityModule(), fx.Populate(&core, &extract))
			require.NoError(t, fx.ValidateApp(opts...))
		})

		t.Run("DB / HTTP client 計装が要求する pgx tracer と transport を提供する", func(t *testing.T) {
			t.Parallel()

			var (
				pgxTracer *otelpgx.Tracer
				transport *otelhttpclient.HTTPClientTransport
			)

			opts := append(obsDeps(t), ObservabilityModule(), fx.Populate(&pgxTracer, &transport))
			require.NoError(t, fx.ValidateApp(opts...))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配線では TracerFactory が解決できずグラフ検証に失敗する", func(t *testing.T) {
			t.Parallel()

			var tf observability.TracerFactory

			opts := append(obsDeps(t), fx.Populate(&tf))
			require.Error(t, fx.ValidateApp(opts...))
		})
	})
}

func observabilityBuildError(t *testing.T, traces, metrics, logs, endpoint string) error {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Observability.TracesExporter = traces
		in.Observability.MetricsExporter = metrics
		in.Observability.LogsExporter = logs
		in.Endpoint.OTLP = endpoint
	})

	return fx.New(
		lifecycle.Module(),
		ObservabilityModule(),
		fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
		fx.Supply(config.NewObservabilityConfig(cfg), config.NewEndpointConfig(cfg), config.NewApplicationConfig(cfg)),
		fx.Provide(system.NewBuildInfo),
		fx.NopLogger,
	).Err()
}

// TestObservabilityModule_SignalSwitches は、otel と prometheus の global を差し替えるため直列に実行します。
func TestObservabilityModule_SignalSwitches(t *testing.T) {
	const (
		samplerEnv = "OTEL_TRACES_SAMPLER"
		alwaysOff  = "always_off"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Run("全信号が無効なら何も送らず相関IDも付けない", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{},
				http:       testkit.SpanState{},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: false,
			}, observeSignals(t, signalSwitches{}))
		})

		t.Run("tracesだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/traces"},
				http:       testkit.SpanState{Valid: true, Recording: true},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp"}))
		})

		t.Run("metricsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/metrics"},
				http:       testkit.SpanState{},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{metrics: "otlp"}))
		})

		t.Run("traces・metricsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/metrics", "/v1/traces"},
				http:       testkit.SpanState{Valid: true, Recording: true},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", metrics: "otlp"}))
		})

		t.Run("logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs"},
				http:       testkit.SpanState{},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{logs: "otlp"}))
		})

		t.Run("traces・logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/traces"},
				http:       testkit.SpanState{Valid: true, Recording: true},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", logs: "otlp"}))
		})

		t.Run("metrics・logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/metrics"},
				http:       testkit.SpanState{},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{metrics: "otlp", logs: "otlp"}))
		})

		t.Run("全信号が有効なら3つのパスへ送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOff)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/metrics", "/v1/traces"},
				http:       testkit.SpanState{Valid: true, Recording: true},
				usecase:    testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", metrics: "otlp", logs: "otlp"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("有効な信号の送信先が空なら、SDKの環境変数に宛先があっても、どの信号でも構築を止める", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", testkit.NewOTLPReceiver(t).URL())
			testkit.PreserveGlobalProviders(t)

			require.ErrorContains(t, observabilityBuildError(t, "otlp", "none", "none", ""), "ENDPOINT_OTLP")
			require.ErrorContains(t, observabilityBuildError(t, "none", "otlp", "none", ""), "ENDPOINT_OTLP")
			require.ErrorContains(t, observabilityBuildError(t, "none", "none", "otlp", ""), "ENDPOINT_OTLP")
		})

		t.Run("ほかの信号の誤記で止めるときは、有効なtracesのProviderも登録しない", func(t *testing.T) {
			receiver := testkit.NewOTLPReceiver(t)
			t.Setenv(samplerEnv, alwaysOff)
			testkit.PreserveGlobalProviders(t)

			require.ErrorContains(t, observabilityBuildError(t, "otlp", "console", "none", receiver.URL()), "OBS_METRICS_EXPORTER")
			assert.Equal(t, testkit.SpanState{}, globalHTTPSpanState(t))
		})
	})
}
