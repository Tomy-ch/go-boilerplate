package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/system"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

func newTestResource(t *testing.T) *resource.Resource {
	t.Helper()

	appCfg := config.NewApplicationConfig(config.MockConfigForTest(t))
	res, err := NewResource(appCfg, system.NewBuildInfo())
	require.NoError(t, err)

	return res
}

func newTestObsCfg(t *testing.T, edits ...func(*config.Loader)) config.ObservabilityConfig {
	t.Helper()
	return config.NewObservabilityConfig(config.MockConfigForTest(t, edits...))
}

func newTestEndpointCfg(t *testing.T, edits ...func(*config.Loader)) config.EndpointConfig {
	t.Helper()
	return config.NewEndpointConfig(config.MockConfigForTest(t, edits...))
}

// shutdownMeterProvider は、PeriodicReader の最終 export を伴う Shutdown を
// ローカル境界の短い deadline で打ち切る（送出可否は検証対象外。goroutine の後始末のみが目的）。
func shutdownMeterProvider(t *testing.T, mp *sdkmetric.MeterProvider) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = mp.Shutdown(ctx)
}

func TestNewResource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アプリ設定とビルド情報からサービス識別属性を付与したリソースを生成する", func(t *testing.T) {
			t.Parallel()

			appCfg := config.NewApplicationConfig(config.MockConfigForTest(t))
			bi := system.NewBuildInfo()

			res, err := NewResource(appCfg, bi)

			require.NoError(t, err)
			require.NotNil(t, res)
			set := res.Set()

			name, ok := set.Value(semconv.ServiceNameKey)
			require.True(t, ok)
			assert.Equal(t, appCfg.Name(), name.AsString())

			env, ok := set.Value(semconv.DeploymentEnvironmentNameKey)
			require.True(t, ok)
			assert.Equal(t, appCfg.Env(), env.AsString())

			version, ok := set.Value(semconv.ServiceVersionKey)
			require.True(t, ok)
			assert.Equal(t, bi.Version(), version.AsString())

			revision, ok := set.Value(attribute.Key("service.revision"))
			require.True(t, ok)
			assert.Equal(t, bi.Revision(), revision.AsString())

			buildDate, ok := set.Value(attribute.Key("service.build_date"))
			require.True(t, ok)
			assert.Equal(t, bi.BuildDate(), buildDate.AsString())
		})
	})
}

//nolint:paralleltest // otel グローバル状態(TracerProvider/Propagator)を差し替えるため並列化不可
func TestNewTracerProvider(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("trace有効(http)で伝播器を設定しグローバルなTracerProviderを構築する", func(t *testing.T) {
			prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			t.Cleanup(func() {
				otel.SetTracerProvider(prevTP)
				otel.SetTextMapPropagator(prevProp)
			})

			tp, err := NewTracerProvider(newTestObsCfg(t), newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, tp)
			assert.Same(t, tp, otel.GetTracerProvider())

			fields := otel.GetTextMapPropagator().Fields()
			assert.Contains(t, fields, "traceparent")
			assert.Contains(t, fields, "baggage")

			require.NoError(t, tp.Shutdown(context.Background()))
		})

		t.Run("親の無いspanは、環境変数が採取しない指定でも採取する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_off")
			prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			t.Cleanup(func() {
				otel.SetTracerProvider(prevTP)
				otel.SetTextMapPropagator(prevProp)
			})
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.TracesExporter = "none" })

			tp, err := NewTracerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))
			require.NoError(t, err)
			_, span := tp.Tracer("test").Start(t.Context(), "root")
			defer span.End()

			assert.True(t, span.SpanContext().IsSampled())
		})

		t.Run("採取しない外の親を持つspanは、環境変数が採取する指定でも採取しない", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			t.Cleanup(func() {
				otel.SetTracerProvider(prevTP)
				otel.SetTextMapPropagator(prevProp)
			})
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.TracesExporter = "none" })
			parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, Remote: true})

			tp, err := NewTracerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))
			require.NoError(t, err)
			_, span := tp.Tracer("test").Start(trace.ContextWithRemoteSpanContext(t.Context(), parent), "child")
			defer span.End()

			assert.Equal(t, parent.TraceID(), span.SpanContext().TraceID())
			assert.False(t, span.SpanContext().IsSampled())
		})

		t.Run("trace有効(grpc)でも構築できる", func(t *testing.T) {
			prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			t.Cleanup(func() {
				otel.SetTracerProvider(prevTP)
				otel.SetTextMapPropagator(prevProp)
			})

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })

			tp, err := NewTracerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, tp)
			require.NoError(t, tp.Shutdown(context.Background()))
		})

		t.Run("trace無効ならBatcherを付けずに構築する", func(t *testing.T) {
			prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
			t.Cleanup(func() {
				otel.SetTracerProvider(prevTP)
				otel.SetTextMapPropagator(prevProp)
			})

			obsCfg := newTestObsCfg(t, func(in *config.Loader) {
				in.Observability.TracesExporter = ""
				in.Observability.MetricsExporter = ""
				in.Observability.LogsExporter = ""
				in.Observability.OTLPProtocol = "invalid-protocol"
			})

			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = "://bad" })

			tp, err := NewTracerProvider(obsCfg, epCfg, newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, tp)
			require.NoError(t, tp.Shutdown(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("不正なOTLPプロトコルが指定された場合はエラーを返す", func(t *testing.T) {
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			tp, err := NewTracerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, tp)
		})

		t.Run("自分の信号は正しくても、ほかの信号が誤記ならエラーを返す", func(t *testing.T) {
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.LogsExporter = "console" })

			tp, err := NewTracerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorContains(t, err, "OBS_LOGS_EXPORTER")
			assert.Nil(t, tp)
		})
	})
}

func Test_newSpanExporter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("http/protobuf 指定で exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolHTTP })

			exp, err := newSpanExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.NoError(t, err)
			require.NotNil(t, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("grpc 指定で ENDPOINT_OTLP の宛先へ gRPC の Export を呼ぶ", func(t *testing.T) {
			t.Parallel()

			received := make(chan []string, 1)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				received <- []string{r.Proto, r.Host, r.URL.Path, r.Header.Get("Content-Type")}

				w.Header().Set("Content-Type", "application/grpc")
				w.Header().Set("Trailer", "Grpc-Status")
				_, _ = w.Write(make([]byte, 5))
				w.Header().Set("Grpc-Status", "0")
			}))
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetHTTP1(true)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })
			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = server.URL })

			exp, err := newSpanExporter(context.Background(), obsCfg, epCfg)
			require.NoError(t, err)

			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp), sdktrace.WithSampler(sdktrace.AlwaysSample()))
			_, span := tp.Tracer("test").Start(context.Background(), "op")
			span.End()
			require.NoError(t, tp.Shutdown(context.Background()))

			require.Len(t, received, 1)
			assert.Equal(t, []string{
				"HTTP/2.0",
				server.Listener.Addr().String(),
				"/opentelemetry.proto.collector.trace.v1.TraceService/Export",
				"application/grpc",
			}, <-received)
		})

		t.Run("途中のパスを残して信号のパスへ送る", func(t *testing.T) {
			t.Parallel()

			receiver := testkit.NewOTLPReceiver(t)
			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = receiver.URL() + "/otlp" })

			exp, err := newSpanExporter(context.Background(), newTestObsCfg(t), epCfg)
			require.NoError(t, err)

			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp), sdktrace.WithSampler(sdktrace.AlwaysSample()))
			_, span := tp.Tracer("test").Start(context.Background(), "op")
			span.End()
			require.NoError(t, tp.Shutdown(context.Background()))

			assert.Equal(t, []string{"/otlp/v1/traces"}, receiver.Paths())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未知のプロトコル指定はエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			exp, err := newSpanExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, exp)
		})

		t.Run("exporterがotlp以外の語なら信号の変数名を示すエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.TracesExporter = "console" })

			exp, err := newSpanExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidExporter)
			require.ErrorContains(t, err, "OBS_TRACES_EXPORTER")
			assert.Nil(t, exp)
		})
	})
}

func Test_newMetricExporter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("http/protobuf 指定で HTTP exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolHTTP })

			exp, err := newMetricExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.NoError(t, err)
			assert.IsType(t, &otlpmetrichttp.Exporter{}, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("grpc 指定で gRPC exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })

			exp, err := newMetricExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.NoError(t, err)
			assert.IsType(t, &otlpmetricgrpc.Exporter{}, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("途中のパスを残して信号のパスへ送る", func(t *testing.T) {
			t.Parallel()

			receiver := testkit.NewOTLPReceiver(t)
			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = receiver.URL() + "/otlp" })

			exp, err := newMetricExporter(context.Background(), newTestObsCfg(t), epCfg)
			require.NoError(t, err)

			mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)))
			counter, err := mp.Meter("test").Int64Counter("count")
			require.NoError(t, err)
			counter.Add(context.Background(), 1)
			require.NoError(t, mp.Shutdown(context.Background()))

			assert.Equal(t, []string{"/otlp/v1/metrics"}, receiver.Paths())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未知のプロトコル指定はエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			exp, err := newMetricExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, exp)
		})

		t.Run("exporterがotlp以外の語なら信号の変数名を示すエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.MetricsExporter = "console" })

			exp, err := newMetricExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidExporter)
			require.ErrorContains(t, err, "OBS_METRICS_EXPORTER")
			assert.Nil(t, exp)
		})
	})
}

func Test_newMetricReader(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("exporter 構築成功なら PeriodicReader を返す", func(t *testing.T) {
			t.Parallel()

			reader, err := newMetricReader(context.Background(), newTestObsCfg(t), newTestEndpointCfg(t))

			require.NoError(t, err)
			require.NotNil(t, reader)
			require.NoError(t, reader.Shutdown(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("exporter 構築失敗のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			reader, err := newMetricReader(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, reader)
		})
	})
}

func TestProvideTracerProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("具象TracerProviderをtrace.TracerProviderインターフェースとして返す", func(t *testing.T) {
			t.Parallel()

			tp := sdktrace.NewTracerProvider()

			got := ProvideTracerProvider(tp)

			assert.Same(t, tp, got)
		})
	})
}

func TestProvideMeterProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("具象MeterProviderをmetric.MeterProviderインターフェースとして返す", func(t *testing.T) {
			t.Parallel()

			mp := sdkmetric.NewMeterProvider()

			got := ProvideMeterProvider(mp)

			assert.Same(t, mp, got)
		})
	})
}

//nolint:paralleltest // otel グローバル状態(MeterProvider)を差し替えるため並列化不可
func TestNewMeterProvider(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("metric有効(http)でグローバルなMeterProviderを構築する", func(t *testing.T) {
			prevMP := otel.GetMeterProvider()
			t.Cleanup(func() { otel.SetMeterProvider(prevMP) })

			mp, err := NewMeterProvider(newTestObsCfg(t), newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, mp)
			assert.Same(t, mp, otel.GetMeterProvider())

			shutdownMeterProvider(t, mp)
		})

		t.Run("metric有効(grpc)でも構築できる", func(t *testing.T) {
			prevMP := otel.GetMeterProvider()
			t.Cleanup(func() { otel.SetMeterProvider(prevMP) })

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })

			mp, err := NewMeterProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, mp)
			shutdownMeterProvider(t, mp)
		})

		t.Run("metric無効ならReaderを付けずランタイム計装も行わない", func(t *testing.T) {
			prevMP := otel.GetMeterProvider()
			t.Cleanup(func() { otel.SetMeterProvider(prevMP) })

			obsCfg := newTestObsCfg(t, func(in *config.Loader) {
				in.Observability.TracesExporter = ""
				in.Observability.MetricsExporter = ""
				in.Observability.LogsExporter = ""
				in.Observability.OTLPProtocol = "invalid-protocol"
			})

			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = "://bad" })

			mp, err := NewMeterProvider(obsCfg, epCfg, newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, mp)
			require.NoError(t, mp.Shutdown(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("不正なOTLPプロトコルが指定された場合はエラーを返す", func(t *testing.T) {
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			mp, err := NewMeterProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, mp)
		})

		t.Run("自分の信号は正しくても、ほかの信号が誤記ならエラーを返す", func(t *testing.T) {
			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.TracesExporter = "console" })

			mp, err := NewMeterProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorContains(t, err, "OBS_TRACES_EXPORTER")
			assert.Nil(t, mp)
		})
	})
}
