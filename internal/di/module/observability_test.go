package module

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/system"
)

// signalSwitches は、信号ごとの exporter の設定値です。空文字列は無効を表します。
type signalSwitches struct {
	traces  string
	metrics string
	logs    string
}

// signalOutcome は、信号の設定の組ごとに外から見える結果です。
type signalOutcome struct {
	paths      []string
	span       testkit.SpanState
	correlated bool
}

// startObservability は、本番のモジュールを sw の設定で起動し、停止する関数を返します。
func startObservability(
	t *testing.T, sw signalSwitches, protocol, endpoint string, populate ...any,
) func(context.Context) error {
	t.Helper()

	testkit.PreserveGlobalProviders(t)
	registerer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = registerer })

	cfg := config.MockConfigForTest(t)
	obsCfg := config.NewObservabilityConfig(cfg)
	obsCfg.SetObservabilityTracesExporter(t, sw.traces)
	obsCfg.SetObservabilityMetricsExporter(t, sw.metrics)
	obsCfg.SetObservabilityLogsExporter(t, sw.logs)
	obsCfg.SetObservabilityOTLPProtocol(t, protocol)
	epCfg := config.NewEndpointConfig(cfg)
	epCfg.SetEndpointOTLP(t, endpoint)

	app := fx.New(
		lifecycle.Module(),
		ObservabilityModule(),
		fx.Supply(obsCfg, epCfg, config.NewApplicationConfig(cfg)),
		fx.Provide(system.NewBuildInfo),
		fx.Populate(populate...),
		fx.NopLogger,
	)
	require.NoError(t, app.Start(context.Background()))

	return app.Stop
}

// observeSignals は、span とログを 1 件ずつ出してから停止し、その結果を返します。
func observeSignals(t *testing.T, sw signalSwitches) signalOutcome {
	t.Helper()

	var (
		tf      observability.TracerFactory
		core    logging.LogCore
		extract logging.TraceExtractor
	)
	receiver := testkit.NewOTLPReceiver(t)
	stop := startObservability(t, sw, "http/protobuf", receiver.URL(), &tf, &core, &extract)

	base, out := logging.NewJSONTestLogger(t, logging.LevelInfo(), logging.LevelError(), extract, time.Unix(0, 0))
	ctx, end := tf.Usecase().Start(context.Background())
	logging.WithCore(base, core).Info(ctx, "signal")
	outcome := signalOutcome{
		span:       testkit.SpanStateOf(ctx),
		correlated: strings.Contains(out(), `"trace_id":`) && strings.Contains(out(), `"span_id":`),
	}
	end()
	require.NoError(t, stop(context.Background()))
	outcome.paths = receiver.Paths()

	return outcome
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
				fx.Provide(func() *config.ApplicationConfig {
					return config.NewApplicationConfig(config.MockConfigForTest(t))
				}),
				fx.Provide(func() *config.ObservabilityConfig {
					oc := config.NewObservabilityConfig(config.MockConfigForTest(t))
					oc.SetObservabilityTracesExporter(t, "")
					oc.SetObservabilityMetricsExporter(t, "")
					oc.SetObservabilityLogsExporter(t, "")
					return oc
				}),
				fx.Provide(func() *config.EndpointConfig {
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
			fx.Provide(func() *config.ApplicationConfig {
				return config.NewApplicationConfig(config.MockConfigForTest(t))
			}),
			fx.Provide(func() *config.ObservabilityConfig {
				return config.NewObservabilityConfig(config.MockConfigForTest(t))
			}),
			fx.Provide(func() *config.EndpointConfig {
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
				transport *observability.HTTPClientTransport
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

// TestObservabilityModule_SignalSwitches は、otel と prometheus の global を差し替えるため直列に実行します。
// 採取の環境変数は、実行環境の値が span の状態を変えないよう各ケースで固定します。
func TestObservabilityModule_SignalSwitches(t *testing.T) {
	const (
		samplerEnv = "OTEL_TRACES_SAMPLER"
		alwaysOn   = "parentbased_always_on"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Run("全信号が無効なら何も送らず相関IDも付けない", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: false,
			}, observeSignals(t, signalSwitches{}))
		})

		t.Run("tracesだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/traces"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp"}))
		})

		t.Run("metricsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/metrics"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{metrics: "otlp"}))
		})

		t.Run("traces・metricsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/metrics", "/v1/traces"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", metrics: "otlp"}))
		})

		t.Run("logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{logs: "otlp"}))
		})

		t.Run("traces・logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/traces"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", logs: "otlp"}))
		})

		t.Run("metrics・logsだけが有効ならその信号だけを送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/metrics"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{metrics: "otlp", logs: "otlp"}))
		})

		t.Run("全信号が有効なら3つのパスへ送る", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			assert.Equal(t, signalOutcome{
				paths:      []string{"/v1/logs", "/v1/metrics", "/v1/traces"},
				span:       testkit.SpanState{Valid: true, Recording: true},
				correlated: true,
			}, observeSignals(t, signalSwitches{traces: "otlp", metrics: "otlp", logs: "otlp"}))
		})

		t.Run("grpcでも3信号を構築して起動できる", func(t *testing.T) {
			t.Setenv(samplerEnv, alwaysOn)

			var tf observability.TracerFactory
			stop := startObservability(t, signalSwitches{traces: "otlp", metrics: "otlp", logs: "otlp"},
				"grpc", "http://127.0.0.1:1", &tf)
			assert.NotNil(t, tf)

			// 受信口が無いため最終の送出は成功しない。goroutine の後始末だけを短い期限で行う。
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_ = stop(ctx)
		})
	})
}
