package provider

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net"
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
	handshakeLimit     = 10 * time.Second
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

type handshakeResult struct {
	clientHello bool
	err         error
}

type handshakeServer struct {
	endpoint string
	caFile   string
	results  <-chan handshakeResult
}

// newHandshakeServer は、最初の TLS のハンドシェイクの結果を渡してから、onResult を呼ぶ受信口です。
func newHandshakeServer(t *testing.T, onResult func()) handshakeServer {
	t.Helper()

	issuer := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(issuer.Close)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	results := make(chan handshakeResult, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		var result handshakeResult
		cfg := &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: issuer.TLS.Certificates,
			NextProtos:   []string{"h2", "http/1.1"},
		}
		cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
			result.clientHello = true

			return cfg, nil
		}
		result.err = tls.Server(conn, cfg).HandshakeContext(t.Context())
		results <- result
		onResult()
	}()

	return handshakeServer{
		endpoint: "https://" + listener.Addr().String(), caFile: writeServerCA(t, issuer), results: results,
	}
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

func assertRejectsEnvCA(
	t *testing.T, signal, protocol string, export func(ctx context.Context, t *testing.T, protocol, endpoint string) error,
) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), handshakeLimit)
	defer cancel()
	server := newHandshakeServer(t, cancel)
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_" + signal + "_"} {
		t.Setenv(prefix+"CERTIFICATE", server.caFile)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_"+signal+"_INSECURE", "true")

	require.Error(t, export(ctx, t, protocol, server.endpoint))
	<-ctx.Done()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	result := <-server.results
	assert.True(t, result.clientHello)
	require.Error(t, result.err)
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
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "TRACES", protocolHTTP, exportSpan)
		})

		t.Run("tracesのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "TRACES", protocolGRPC, exportSpan)
		})

		t.Run("metricsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "METRICS", protocolHTTP, exportMetrics)
		})

		t.Run("metricsのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "METRICS", protocolGRPC, exportMetrics)
		})

		t.Run("logsのHTTPは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "LOGS", protocolHTTP, exportLog)
		})

		t.Run("logsのgRPCは、環境変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
			assertRejectsEnvCA(t, "LOGS", protocolGRPC, exportLog)
		})
	})
}
