package provider

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const (
	conflictingHeader  = "x-from-env"
	conflictingTimeout = "1"
	responseDelay      = 50 * time.Millisecond
)

type exportRequest struct {
	contentType  string
	encoding     string
	grpcEncoding string
	header       string
}

// newExportServer は、HTTP と平文の gRPC の送信を受け、環境変数の期限より遅く成功を返す受信口です。
func newExportServer(t *testing.T) (*httptest.Server, <-chan exportRequest) {
	t.Helper()

	received := make(chan exportRequest, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		received <- exportRequest{
			contentType: r.Header.Get("Content-Type"), encoding: r.Header.Get("Content-Encoding"),
			grpcEncoding: r.Header.Get("Grpc-Encoding"), header: r.Header.Get(conflictingHeader),
		}
		time.Sleep(responseDelay)

		if r.Header.Get("Content-Type") != "application/grpc" {
			w.WriteHeader(http.StatusOK)

			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		_, _ = w.Write(make([]byte, 5))
		w.Header().Set("Grpc-Status", "0")
	}))
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetHTTP1(true)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	t.Cleanup(server.Close)

	return server, received
}

// writeServerCA は、TLS で起動した server の証明書を、CA のファイルとして書き出します。
func writeServerCA(t *testing.T, server *httptest.Server) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, fs.OS{}.WriteFile(path, block, 0o600))

	return path
}

func newServerCAFile(t *testing.T) string {
	t.Helper()

	server := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	return writeServerCA(t, server)
}

// setConflictingOTLPEnv は、証明書のほかの送信の設定を、共通の変数と signal の変数の両方で既定と違う値にします。
func setConflictingOTLPEnv(t *testing.T, signal string) {
	t.Helper()

	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_" + signal + "_"} {
		t.Setenv(prefix+"HEADERS", conflictingHeader+"=set")
		t.Setenv(prefix+"COMPRESSION", "gzip")
		t.Setenv(prefix+"TIMEOUT", conflictingTimeout)
		t.Setenv(prefix+"PROTOCOL", "http/json")
	}
}

func newExportCfg(t *testing.T, protocol, endpoint string) (config.ObservabilityConfig, config.EndpointConfig) {
	t.Helper()

	return newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocol }),
		newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = endpoint })
}

func exportSpan(t *testing.T, protocol, endpoint string) error {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newSpanExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	_, span := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample())).Tracer("test").Start(t.Context(), "op")
	span.End()
	ended, ok := span.(sdktrace.ReadOnlySpan)
	require.True(t, ok)

	return exp.ExportSpans(t.Context(), []sdktrace.ReadOnlySpan{ended})
}

func newTestMetricExporter(t *testing.T, protocol, endpoint string) sdkmetric.Exporter {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newMetricExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	return exp
}

func exportMetrics(t *testing.T, protocol, endpoint string) error {
	t.Helper()

	return newTestMetricExporter(t, protocol, endpoint).
		Export(t.Context(), &metricdata.ResourceMetrics{Resource: newTestResource(t)})
}

func exportLog(t *testing.T, protocol, endpoint string) error {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newLogExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	return exp.Export(t.Context(), make([]sdklog.Record, 1))
}

func Test_grpcCredentials(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpsの送信先はTLSで送る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "tls", grpcCredentials("https://collector:4317").Info().SecurityProtocol)
		})

		t.Run("httpの送信先は平文で送る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "insecure", grpcCredentials("http://collector:4317").Info().SecurityProtocol)
		})
	})
}

func TestOTLPExportersIgnoreEnv(t *testing.T) {
	httpRequest := exportRequest{contentType: "application/x-protobuf"}
	grpcRequest := exportRequest{contentType: "application/grpc"}

	t.Run("正常系", func(t *testing.T) {
		t.Run("tracesのHTTPの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "TRACES")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportSpan(t, protocolHTTP, server.URL))
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("tracesのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "TRACES")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportSpan(t, protocolGRPC, server.URL))
			assert.Equal(t, grpcRequest, <-received)
		})

		t.Run("metricsのHTTPの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "METRICS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportMetrics(t, protocolHTTP, server.URL))
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("metricsのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "METRICS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportMetrics(t, protocolGRPC, server.URL))
			assert.Equal(t, grpcRequest, <-received)
		})

		t.Run("logsのHTTPの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "LOGS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportLog(t, protocolHTTP, server.URL))
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("logsのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "LOGS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportLog(t, protocolGRPC, server.URL))
			assert.Equal(t, grpcRequest, <-received)
		})

		t.Run("metricsのHTTPの集計の形式は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "delta")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION", "base2_exponential_bucket_histogram")

			exp := newTestMetricExporter(t, protocolHTTP, "http://localhost:4318")

			assert.Equal(t, metricdata.CumulativeTemporality, exp.Temporality(sdkmetric.InstrumentKindCounter))
			assert.IsType(t, sdkmetric.AggregationExplicitBucketHistogram{}, exp.Aggregation(sdkmetric.InstrumentKindHistogram))
		})

		t.Run("metricsのgRPCの集計の形式は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "delta")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION", "base2_exponential_bucket_histogram")

			exp := newTestMetricExporter(t, protocolGRPC, "http://localhost:4317")

			assert.Equal(t, metricdata.CumulativeTemporality, exp.Temporality(sdkmetric.InstrumentKindCounter))
			assert.IsType(t, sdkmetric.AggregationExplicitBucketHistogram{}, exp.Aggregation(sdkmetric.InstrumentKindHistogram))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("tracesのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received := newExportServer(t)
			server.StartTLS()
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))

			require.ErrorContains(t, exportSpan(t, protocolHTTP, server.URL), "failed to verify certificate")
			assert.Empty(t, received)
		})

		t.Run("metricsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received := newExportServer(t)
			server.StartTLS()
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))

			require.ErrorContains(t, exportMetrics(t, protocolHTTP, server.URL), "failed to verify certificate")
			assert.Empty(t, received)
		})

		t.Run("logsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received := newExportServer(t)
			server.StartTLS()
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))

			require.ErrorContains(t, exportLog(t, protocolHTTP, server.URL), "failed to verify certificate")
			assert.Empty(t, received)
		})
	})
}
