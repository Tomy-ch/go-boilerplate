package observability

import (
	"context"
	_ "embed"
	"math"
	"regexp"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/trace"
)

var (
	//go:embed testdata/log_core.golden
	logCoreGolden string

	logSourcePath = regexp.MustCompile(`(code\.file\.path=STRING:")[^"]*(/internal/logging/)`)
	logSourceLine = regexp.MustCompile(`(code\.line\.number=INT64:")\d+`)
	logStack      = regexp.MustCompile(
		`(exception\.stacktrace=STRING:")go-boilerplate/internal/logging\.\(\*logger\)\.Error.*"`,
	)
)

// plainError は、書式化の拡張を持たない最小のエラーです。
type plainError string

// Error は、エラーの文字列を返します。
func (e plainError) Error() string { return string(e) }

// shutdownLoggerProvider は、BatchProcessor の最終 export を伴う Shutdown を
// ローカル境界の短い deadline で打ち切る（送出可否は検証対象外。goroutine の後始末のみが目的）。
func shutdownLoggerProvider(t *testing.T, lp *sdklog.LoggerProvider) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = lp.Shutdown(ctx)
}

func newTestAppCfg(t *testing.T) *config.ApplicationConfig {
	t.Helper()
	return config.NewApplicationConfig(config.MockConfigForTest(t))
}

func TestNewLoggerProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("log有効(http)でLoggerProviderを構築する", func(t *testing.T) {
			t.Parallel()

			lp, err := NewLoggerProvider(newTestObsCfg(t), newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, lp)
			shutdownLoggerProvider(t, lp)
		})

		t.Run("log有効(grpc)でも構築できる", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityOTLPProtocol(t, protocolGRPC)

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, lp)
			shutdownLoggerProvider(t, lp)
		})

		t.Run("log無効ならProcessorを付けずに構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityLogsExporter(t, "")

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, lp)
			require.NoError(t, lp.Shutdown(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正なOTLPプロトコルが指定された場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityOTLPProtocol(t, "invalid-protocol")

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.Error(t, err)
			assert.Nil(t, lp)
		})
	})
}

func Test_newLogExporter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("endpoint未設定(http)でも既定値で exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityOTLPProtocol(t, protocolHTTP)
			epCfg := newTestEndpointCfg(t)
			epCfg.SetEndpointOTLP(t, "")

			exp, err := newLogExporter(context.Background(), obsCfg, epCfg)

			require.NoError(t, err)
			require.NotNil(t, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("endpoint未設定(grpc)でも既定値で exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityOTLPProtocol(t, protocolGRPC)
			epCfg := newTestEndpointCfg(t)
			epCfg.SetEndpointOTLP(t, "")

			exp, err := newLogExporter(context.Background(), obsCfg, epCfg)

			require.NoError(t, err)
			require.NotNil(t, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})
	})
}

func Test_ensureOTLPPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("path無しなら補う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://observability:4318/v1/logs", ensureOTLPPath("http://observability:4318", otlpLogsPath))
		})

		t.Run("末尾スラッシュも補う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://observability:4318/v1/logs", ensureOTLPPath("http://observability:4318/", otlpLogsPath))
		})

		t.Run("path有りならそのまま", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "http://observability:4318/custom", ensureOTLPPath("http://observability:4318/custom", otlpLogsPath))
		})

		t.Run("パース不能ならそのまま", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "://bad", ensureOTLPPath("://bad", otlpLogsPath))
		})
	})
}

func TestNewLogCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("log有効なら otelzap core を返す", func(t *testing.T) {
			t.Parallel()

			lp := sdklog.NewLoggerProvider()
			core := NewLogCore(newTestObsCfg(t), newTestAppCfg(t), lp)

			assert.NotNil(t, core)
		})

		t.Run("OTLPへ渡すレコードが期待値と一致する", func(t *testing.T) {
			t.Parallel()

			at := time.Date(2026, 1, 2, 3, 4, 5, 678_900_000, time.FixedZone("JST", 9*60*60))
			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
				TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
				SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
				TraceFlags: trace.FlagsSampled,
			}))
			obsCfg := newTestObsCfg(t)
			rec := testkit.NewLogRecorder(t)
			base, _ := logging.NewJSONTestLogger(
				t, logging.LevelInfo(), logging.LevelError(), NewTraceExtractor(obsCfg), at,
			)
			l := logging.WithCore(base, NewLogCore(obsCfg, newTestAppCfg(t), rec.LoggerProvider()))

			l.Debug(ctx, "元のLoggerで無効なレベル")
			l.Named("component").Info(ctx, "項目",
				logging.String("string", "値"),
				logging.Strings("strings", []string{"b", "a"}),
				logging.Int("int", -1),
				logging.Int64("int64", math.MaxInt64),
				logging.DurationMs("duration_ms", 1500*time.Microsecond),
				logging.Bool("bool", true),
				logging.Any("any", map[string]int{"a": 1}),
				logging.Error(logging.InternalErrorKey, plainError("失敗")),
			)
			l.Error(ctx, "エラー", logging.Error(logging.ErrorKey, plainError("失敗")))

			got := logSourcePath.ReplaceAllString(rec.Render(), "${1}<root>${2}")
			got = logSourceLine.ReplaceAllString(got, "${1}<line>")
			got = logStack.ReplaceAllString(got, `${1}<stack>"`)
			assert.Equal(t, logCoreGolden, got)
		})

		t.Run("log無効なら nil を返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t)
			obsCfg.SetObservabilityLogsExporter(t, "")
			lp := sdklog.NewLoggerProvider()

			core := NewLogCore(obsCfg, newTestAppCfg(t), lp)

			assert.Nil(t, core)
		})
	})
}
