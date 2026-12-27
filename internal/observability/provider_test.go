package observability

import (
	"context"
	"io"
	"net"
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
)

func newTestResource(t *testing.T) *resource.Resource {
	t.Helper()

	appCfg := config.NewApplicationConfig(config.MockConfigForTest(t))
	res, err := NewResource(appCfg, system.NewBuildInfo())
	require.NoError(t, err)

	return res
}

func newTestObsCfg(t *testing.T, edits ...func(*config.Loader)) *config.ObservabilityConfig {
	t.Helper()
	return config.NewObservabilityConfig(config.MockConfigForTest(t, edits...))
}

func newTestEndpointCfg(t *testing.T, edits ...func(*config.Loader)) *config.EndpointConfig {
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

func TestNewTextMapPropagator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TraceContextとBaggageの複合伝播器を構築する", func(t *testing.T) {
			t.Parallel()

			prop := NewTextMapPropagator()
			require.NotNil(t, prop)

			fields := prop.Fields()
			assert.Contains(t, fields, "traceparent")
			assert.Contains(t, fields, "baggage")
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

		t.Run("grpc 指定で HTTP/2 の接続の先頭を送る", func(t *testing.T) {
			t.Parallel()

			const (
				http2Preface = "PRI * HTTP/2.0"
				limit        = 10 * time.Second
			)

			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })

			received := make(chan string, 1)
			go func() {
				defer close(received)

				conn, acceptErr := listener.Accept()
				if acceptErr != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_ = conn.SetReadDeadline(time.Now().Add(limit))

				head := make([]byte, len(http2Preface))
				if _, readErr := io.ReadFull(conn, head); readErr == nil {
					received <- string(head)
				}
			}()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })
			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = "http://" + listener.Addr().String() })

			exp, err := newSpanExporter(t.Context(), obsCfg, epCfg)
			require.NoError(t, err)

			tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithBatcher(exp))
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				defer cancel()

				_ = tp.Shutdown(ctx)
			})

			_, span := tp.Tracer("test").Start(t.Context(), "op")
			span.End()

			flushCtx, cancelFlush := context.WithTimeout(t.Context(), limit)
			defer cancelFlush()

			go func() { _ = tp.ForceFlush(flushCtx) }()

			select {
			case got := <-received:
				assert.Equal(t, http2Preface, got)
			case <-flushCtx.Done():
				assert.Fail(t, "期限までに接続の先頭が届かない")
			}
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
