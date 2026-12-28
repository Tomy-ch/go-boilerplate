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
	conflictingHeader  = "X-From-Env"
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

// handshakeServer の clientHello と err は、done が閉じた後に読みます。
type handshakeServer struct {
	endpoint    string
	caFile      string
	done        chan struct{}
	clientHello bool
	err         error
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

// newHandshakeServer は、最初の 1 接続の TLS のハンドシェイクの結果だけを残す受信口です。
func newHandshakeServer(t *testing.T) *handshakeServer {
	t.Helper()

	issuer := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(issuer.Close)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &handshakeServer{
		endpoint: "https://" + listener.Addr().String(), caFile: writeServerCA(t, issuer), done: make(chan struct{}),
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: issuer.TLS.Certificates,
		NextProtos:   []string{"h2", "http/1.1"},
	}
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		server.clientHello = true

		return cfg, nil
	}
	go func() {
		defer close(server.done)

		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			server.err = acceptErr

			return
		}
		defer func() { _ = conn.Close() }()

		server.err = tls.Server(conn, cfg).HandshakeContext(t.Context())
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-server.done
	})

	return server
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
	exp, err := newSpanExporter(ctx, obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) })

	_, span := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample())).Tracer("test").Start(ctx, "op")
	span.End()
	ended, ok := span.(sdktrace.ReadOnlySpan)
	require.True(t, ok)

	return exp.ExportSpans(ctx, []sdktrace.ReadOnlySpan{ended})
}

func newTestMetricExporter(ctx context.Context, t *testing.T, protocol, endpoint string) sdkmetric.Exporter {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newMetricExporter(ctx, obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) })

	return exp
}

func exportMetrics(ctx context.Context, t *testing.T, protocol, endpoint string) error {
	t.Helper()

	return newTestMetricExporter(ctx, t, protocol, endpoint).
		Export(ctx, &metricdata.ResourceMetrics{Resource: newTestResource(t)})
}

func exportLog(ctx context.Context, t *testing.T, protocol, endpoint string) error {
	t.Helper()

	obsCfg, epCfg := newExportCfg(t, protocol, endpoint)
	exp, err := newLogExporter(ctx, obsCfg, epCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) })

	return exp.Export(ctx, make([]sdklog.Record, 1))
}

func assertRejectsEnvCA(
	t *testing.T, envPrefix, protocol string, export func(ctx context.Context, t *testing.T, protocol, endpoint string) error,
) {
	t.Helper()

	server := newHandshakeServer(t)
	t.Setenv(envPrefix+"CERTIFICATE", server.caFile)
	t.Setenv(envPrefix+"INSECURE", "true")

	ctx, cancel := context.WithTimeout(t.Context(), handshakeLimit)
	defer cancel()
	go func() {
		select {
		case <-server.done:
			cancel()
		case <-ctx.Done():
		}
	}()

	require.Error(t, export(ctx, t, protocol, server.endpoint))
	<-ctx.Done()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.True(t, server.clientHello)
	var rejected *net.OpError
	require.ErrorAs(t, server.err, &rejected)
	assert.Equal(t, "remote error", rejected.Op)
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

			exp := newTestMetricExporter(t.Context(), t, protocolHTTP, "http://localhost:4318")

			assert.Equal(t, metricdata.CumulativeTemporality, exp.Temporality(sdkmetric.InstrumentKindCounter))
			assert.IsType(t, sdkmetric.AggregationExplicitBucketHistogram{}, exp.Aggregation(sdkmetric.InstrumentKindHistogram))
		})

		t.Run("metricsのgRPCの集計の形式は環境変数で変わらない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "delta")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION", "base2_exponential_bucket_histogram")

			exp := newTestMetricExporter(t.Context(), t, protocolGRPC, "http://localhost:4317")

			assert.Equal(t, metricdata.CumulativeTemporality, exp.Temporality(sdkmetric.InstrumentKindCounter))
			assert.IsType(t, sdkmetric.AggregationExplicitBucketHistogram{}, exp.Aggregation(sdkmetric.InstrumentKindHistogram))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("tracesのHTTPは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolHTTP, exportSpan)
		})

		t.Run("tracesのHTTPは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_TRACES_", protocolHTTP, exportSpan)
		})

		t.Run("tracesのgRPCは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolGRPC, exportSpan)
		})

		t.Run("tracesのgRPCは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_TRACES_", protocolGRPC, exportSpan)
		})

		t.Run("metricsのHTTPは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolHTTP, exportMetrics)
		})

		t.Run("metricsのHTTPは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_METRICS_", protocolHTTP, exportMetrics)
		})

		t.Run("metricsのgRPCは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolGRPC, exportMetrics)
		})

		t.Run("metricsのgRPCは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_METRICS_", protocolGRPC, exportMetrics)
		})

		t.Run("logsのHTTPは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolHTTP, exportLog)
		})

		t.Run("logsのHTTPは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_LOGS_", protocolHTTP, exportLog)
		})

		t.Run("logsのgRPCは、共通の変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_", protocolGRPC, exportLog)
		})

		t.Run("logsのgRPCは、信号ごとの変数で渡したCAの送信先を信用しない", func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", "")
			assertRejectsEnvCA(t, "OTEL_EXPORTER_OTLP_LOGS_", protocolGRPC, exportLog)
		})
	})
}
