package provider

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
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
	// gRPC は証明書を断った後も再試行を待つので、期限で打ち切る。
	untrustedExportLimit = 2 * time.Second
)

type exportRequest struct {
	contentType  string
	encoding     string
	grpcEncoding string
	header       string
}

// newExportServer は、環境変数の期限より遅く成功を返す受信口です。
func newExportServer(t *testing.T) (*httptest.Server, <-chan exportRequest) {
	t.Helper()

	received := make(chan exportRequest, 10)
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
	server.Config.Protocols.SetHTTP2(true)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.EnableHTTP2 = true
	t.Cleanup(server.Close)

	return server, received
}

// newTLSExportServer は、TLS の ClientHello を受けた回数も数える受信口です。
func newTLSExportServer(t *testing.T) (*httptest.Server, <-chan exportRequest, *atomic.Int64) {
	t.Helper()

	server, received := newExportServer(t)
	handshakes := new(atomic.Int64)
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			handshakes.Add(1)

			return server.TLS, nil
		},
	}
	server.StartTLS()

	return server, received, handshakes
}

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

func setConflictingOTLPEnv(t *testing.T, signal string) {
	t.Helper()

	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_" + signal + "_"} {
		t.Setenv(prefix+"ENDPOINT", "https://127.0.0.1:1")
		t.Setenv(prefix+"INSECURE", "false")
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

func exportSpan(ctx context.Context, t *testing.T, protocol, endpoint string) error {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newSpanExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	_, span := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample())).Tracer("test").Start(t.Context(), "op")
	span.End()
	ended, ok := span.(sdktrace.ReadOnlySpan)
	require.True(t, ok)

	return exp.ExportSpans(ctx, []sdktrace.ReadOnlySpan{ended})
}

func newTestMetricExporter(t *testing.T, protocol, endpoint string) sdkmetric.Exporter {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newMetricExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	return exp
}

func exportMetrics(ctx context.Context, t *testing.T, protocol, endpoint string) error {
	t.Helper()

	return newTestMetricExporter(t, protocol, endpoint).
		Export(ctx, &metricdata.ResourceMetrics{Resource: newTestResource(t)})
}

func exportLog(ctx context.Context, t *testing.T, protocol, endpoint string) error {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newLogExporter(t.Context(), obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })

	return exp.Export(ctx, make([]sdklog.Record, 1))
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

			require.NoError(t, exportSpan(t.Context(), t, protocolHTTP, server.URL))
			require.Len(t, received, 1)
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("tracesのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "TRACES")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportSpan(t.Context(), t, protocolGRPC, server.URL))
			require.Len(t, received, 1)
			assert.Equal(t, grpcRequest, <-received)
		})

		t.Run("metricsのHTTPの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "METRICS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportMetrics(t.Context(), t, protocolHTTP, server.URL))
			require.Len(t, received, 1)
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("metricsのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "METRICS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportMetrics(t.Context(), t, protocolGRPC, server.URL))
			require.Len(t, received, 1)
			assert.Equal(t, grpcRequest, <-received)
		})

		t.Run("logsのHTTPの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "LOGS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportLog(t.Context(), t, protocolHTTP, server.URL))
			require.Len(t, received, 1)
			assert.Equal(t, httpRequest, <-received)
		})

		t.Run("logsのgRPCの送信は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", newServerCAFile(t))
			setConflictingOTLPEnv(t, "LOGS")
			server, received := newExportServer(t)
			server.Start()

			require.NoError(t, exportLog(t.Context(), t, protocolGRPC, server.URL))
			require.Len(t, received, 1)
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
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportSpan(ctx, t, protocolHTTP, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})

		t.Run("tracesのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportSpan(ctx, t, protocolGRPC, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})

		t.Run("metricsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportMetrics(ctx, t, protocolHTTP, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})

		t.Run("metricsのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportMetrics(ctx, t, protocolGRPC, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})

		t.Run("logsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportLog(ctx, t, protocolHTTP, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})

		t.Run("logsのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			server, received, handshakes := newTLSExportServer(t)
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeServerCA(t, server))
			ctx, cancel := context.WithTimeout(t.Context(), untrustedExportLimit)
			defer cancel()

			require.Error(t, exportLog(ctx, t, protocolGRPC, server.URL))
			assert.Positive(t, handshakes.Load())
			assert.Empty(t, received)
		})
	})
}
