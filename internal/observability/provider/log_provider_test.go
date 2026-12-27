package provider

import (
	"context"
	_ "embed"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/trace"
)

var (
	//go:embed testdata/log_core.golden
	logCoreGolden string
	//go:embed testdata/log_core_builder.golden
	logCoreBuilderGolden string

	logSource = regexp.MustCompile(`(code\.file\.path=STRING:")[^"]*(/internal/observability/provider/log_provider_test\.go"\n` +
		`  code\.line\.number=INT64:")\d+("\n  code\.function\.name=STRING:"[^"]*\.TestNewLogCore)\.func[\d.]+"`)
	logStack = regexp.MustCompile(
		`(exception\.stacktrace=STRING:")go-boilerplate/internal/observability/provider\.TestNewLogCore\.func[\d.]+\\n.*"`,
	)
	logPosition     = regexp.MustCompile(`(?m)^  code\.(file\.path|line\.number|function\.name)=\w+:"([^"]*)"$`)
	logSeverityBody = regexp.MustCompile(`severity=(\d+) .* body=STRING:"(.+)"\n`)
	logCorrelation  = regexp.MustCompile(`(?m)body=STRING:"(.+)"$|^  (trace_id=\S+ span_id=\S+ flags=\S+)$|^  ((?:trace_id|span_id|other)=[A-Z].*)$`)
	logStackTop     = regexp.MustCompile(`body=STRING:"([^"]+)"\n(?:  .*\n)*?  (code|exception)\.stacktrace=STRING:"([^\\]+)\\n`)
)

// plainError は、書式化の拡張を持たない最小のエラーです。
type plainError string

type verboseError struct{}

// Error は、エラーの文字列を返します。
func (e plainError) Error() string { return string(e) }

// Error は、要約を返します。
func (verboseError) Error() string { return "要約" }

// Format は、書式によらず詳細表記を書き出します。
func (verboseError) Format(s fmt.State, _ rune) { _, _ = fmt.Fprint(s, "要約\n詳細") }

func logTime() time.Time {
	return time.Date(2026, time.January, 2, 3, 4, 5, 678_900_000, time.FixedZone("JST", 9*60*60))
}

// sourcePosition は、これを呼び出した位置を、記録の位置の属性と同じキーと表記で返します。
func sourcePosition() map[string]string {
	pc, file, line, _ := runtime.Caller(1)

	return map[string]string{
		"file.path": file, "line.number": strconv.Itoa(line), "function.name": runtime.FuncForPC(pc).Name(),
	}
}

func infoThroughWrapper(ctx context.Context, l logging.Logger, msg string) {
	l.CallerSkip(1).Info(ctx, msg)
}

func newRecordedLogger(t *testing.T, level logging.Level) (logging.Logger, context.Context, *testkit.LogRecorder) {
	t.Helper()

	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: trace.FlagsSampled,
	}))
	obsCfg := newTestObsCfg(t)
	rec := testkit.NewLogRecorder(t)
	base, _ := logging.NewJSONTestLogger(
		t, level, logging.LevelError(), observability.NewTraceExtractor(obsCfg), logTime(),
	)

	return logging.WithCore(base, NewLogCore(obsCfg, newTestAppCfg(t), rec.LoggerProvider())), ctx, rec
}

// maskLogSource は、実行環境や行の移動で変わるソース位置と自動の stacktrace を伏せます。
func maskLogSource(rendered string) string {
	masked := logSource.ReplaceAllString(rendered, `${1}<root>${2}<line>${3}<closure>"`)

	return logStack.ReplaceAllString(masked, `${1}<stack>"`)
}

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

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, lp)
			shutdownLoggerProvider(t, lp)
		})

		t.Run("log無効ならProcessorを付けずに構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) {
				in.Observability.TracesExporter = ""
				in.Observability.MetricsExporter = ""
				in.Observability.LogsExporter = ""
				in.Observability.OTLPProtocol = "invalid-protocol"
			})

			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = "://bad" })

			lp, err := NewLoggerProvider(obsCfg, epCfg, newTestResource(t))

			require.NoError(t, err)
			require.NotNil(t, lp)
			require.NoError(t, lp.Shutdown(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正なOTLPプロトコルが指定された場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, lp)
		})

		t.Run("自分の信号は正しくても、ほかの信号が誤記ならエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.TracesExporter = "console" })

			lp, err := NewLoggerProvider(obsCfg, newTestEndpointCfg(t), newTestResource(t))

			require.ErrorContains(t, err, "OBS_TRACES_EXPORTER")
			assert.Nil(t, lp)
		})
	})
}

func Test_newLogExporter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("http/protobuf 指定で exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolHTTP })

			exp, err := newLogExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.NoError(t, err)
			assert.IsType(t, &otlploghttp.Exporter{}, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("grpc 指定で exporter を構築する", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = protocolGRPC })

			exp, err := newLogExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.NoError(t, err)
			assert.IsType(t, &otlploggrpc.Exporter{}, exp)
			require.NoError(t, exp.Shutdown(context.Background()))
		})

		t.Run("途中のパスを残して信号のパスへ送る", func(t *testing.T) {
			t.Parallel()

			receiver := testkit.NewOTLPReceiver(t)
			epCfg := newTestEndpointCfg(t, func(in *config.Loader) { in.Endpoint.OTLP = receiver.URL() + "/otlp" })

			exp, err := newLogExporter(context.Background(), newTestObsCfg(t), epCfg)
			require.NoError(t, err)

			var record log.Record
			record.SetBody(attribute.StringValue("line"))
			lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exp)))
			lp.Logger("test").Emit(context.Background(), record)
			require.NoError(t, lp.Shutdown(context.Background()))

			assert.Equal(t, []string{"/otlp/v1/logs"}, receiver.Paths())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正なOTLPプロトコルが指定された場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.OTLPProtocol = "invalid-protocol" })

			exp, err := newLogExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidOTLPProtocol)
			assert.Nil(t, exp)
		})

		t.Run("exporterがotlp以外の語なら信号の変数名を示すエラーを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.LogsExporter = "console" })

			exp, err := newLogExporter(context.Background(), obsCfg, newTestEndpointCfg(t))

			require.ErrorIs(t, err, errInvalidExporter)
			require.ErrorContains(t, err, "OBS_LOGS_EXPORTER")
			assert.Nil(t, exp)
		})
	})
}

// correlations は、記録ごとの本文、標準の相関欄、相関に関わる属性を、受け取った順に返します。
func correlations(rendered string) [][]string {
	records := strings.Split("\n"+rendered, "\nscope=")[1:]
	got := make([][]string, 0, len(records))
	for _, record := range records {
		matches := logCorrelation.FindAllStringSubmatch(record, -1)
		parts := make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, m[1]+m[2]+m[3])
		}
		got = append(got, parts)
	}

	return got
}

func TestLogCoreCorrelation(t *testing.T) {
	t.Parallel()

	const (
		ids       = "trace_id=0102030405060708090a0b0c0d0e0f10 span_id=0102030405060708 flags="
		sampled   = ids + "01"
		noSpan    = "trace_id=00000000000000000000000000000000 span_id=0000000000000000 flags=00"
		traceAttr = `trace_id=STRING:"0102030405060708090a0b0c0d0e0f10"`
		spanAttr  = `span_id=STRING:"0102030405060708"`
	)

	withFlags := func(ctx context.Context, flags trace.TraceFlags) context.Context {
		return trace.ContextWithSpanContext(ctx, trace.SpanContextFromContext(ctx).WithTraceFlags(flags))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準の相関欄はレベルや派生の仕方によらず呼び出しのctxのspanを写す", func(t *testing.T) {
			t.Parallel()

			l, ctx, rec := newRecordedLogger(t, logging.LevelDebug())
			l.Debug(ctx, "debug")
			l.Info(ctx, "info")
			l.Warn(ctx, "warn")
			l.Error(ctx, "error")
			l.Named("component").Info(ctx, "named")
			infoThroughWrapper(ctx, l, "wrapper")
			l.Info(withFlags(ctx, 0), "not sampled")
			l.Info(withFlags(ctx, trace.FlagsRandom), "random")

			assert.Equal(t, [][]string{
				{"debug", sampled, traceAttr, spanAttr},
				{"info", sampled, traceAttr, spanAttr},
				{"warn", sampled, traceAttr, spanAttr},
				{"error", sampled, traceAttr, spanAttr},
				{"named", sampled, traceAttr, spanAttr},
				{"wrapper", sampled, traceAttr, spanAttr},
				{"not sampled", ids + "00", traceAttr, spanAttr},
				{"random", ids + "02", traceAttr, spanAttr},
			}, correlations(rec.Render()))
		})

		t.Run("spanの無いctxでは標準の相関欄も文字列の属性も付かない", func(t *testing.T) {
			t.Parallel()

			l, _, rec := newRecordedLogger(t, logging.LevelInfo())
			l.Info(context.Background(), "no span")

			assert.Equal(t, [][]string{{"no span", noSpan}}, correlations(rec.Render()))
		})

		t.Run("項目に別のctxがあってもnilでない限り呼び出しのctxを使う", func(t *testing.T) {
			t.Parallel()

			var nilCtx context.Context
			l, ctx, rec := newRecordedLogger(t, logging.LevelInfo())
			field := logging.Any("other", trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
				TraceID: trace.TraceID{15: 2}, SpanID: trace.SpanID{7: 3}, TraceFlags: trace.FlagsRandom,
			})))
			l.Info(ctx, "span", field)
			l.Info(context.Background(), "no span", field)
			l.Info(nilCtx, "nil", field)

			assert.Equal(t, [][]string{
				{"span", sampled, traceAttr, spanAttr},
				{"no span", noSpan},
				{"nil", "trace_id=00000000000000000000000000000002 span_id=0000000000000003 flags=02"},
			}, correlations(rec.Render()))
		})

		t.Run("文字列の属性を付けない構成でも標準の相関欄は入る", func(t *testing.T) {
			t.Parallel()

			_, ctx, rec := newRecordedLogger(t, logging.LevelInfo())
			base, _ := logging.NewJSONTestLogger(t, logging.LevelInfo(), logging.LevelError(), nil, logTime())
			core := NewLogCore(newTestObsCfg(t), newTestAppCfg(t), rec.LoggerProvider())
			logging.WithCore(base, core).Info(ctx, "no extractor")

			assert.Equal(t, [][]string{{"no extractor", sampled}}, correlations(rec.Render()))
		})

		t.Run("取り消し済みのctxのログもBatchProcessorを通って相関欄を保つ", func(t *testing.T) {
			t.Parallel()

			_, ctx, rec := newRecordedLogger(t, logging.LevelInfo())
			lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(
				rec, sdklog.WithMaxQueueSize(2), sdklog.WithExportMaxBatchSize(2),
				sdklog.WithExportInterval(time.Hour), sdklog.WithExportTimeout(10*time.Second),
			)))
			t.Cleanup(func() { shutdownLoggerProvider(t, lp) })
			base, _ := logging.NewJSONTestLogger(t, logging.LevelInfo(), logging.LevelError(), nil, logTime())
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			logging.WithCore(base, NewLogCore(newTestObsCfg(t), newTestAppCfg(t), lp)).Info(canceled, "canceled")

			flushCtx, cancelFlush := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancelFlush()
			require.NoError(t, lp.ForceFlush(flushCtx))
			assert.Equal(t, [][]string{{"canceled", sampled}}, correlations(rec.Render()))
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

			l, ctx, rec := newRecordedLogger(t, logging.LevelInfo())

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

			assert.Equal(t, testkit.ExpandModule(logCoreGolden), maskLogSource(rec.Render()))
		})

		t.Run("HTTPとSQLの項目と残りの型のレコードが期待値と一致する", func(t *testing.T) {
			t.Parallel()

			l, ctx, rec := newRecordedLogger(t, logging.LevelInfo())
			b := logging.NewTestLogFieldBuilder(t)

			l.Info(ctx, "request", b.BuildHTTPRequestFields(logging.HTTPRequestLogInput{
				EventType: logging.EventTypeStart, EventAt: logTime(),
				Method: "POST", Path: "/items/:id", URI: "/items/7?b=2&b=1&a=x", RemoteIP: "192.0.2.1",
				Host: "example.com", Scheme: "https", Proto: "HTTP/1.1", UserAgent: "agent/1.0",
				ContentType: "application/json", ContentLength: 42,
				PathParams:  map[string]string{"id": "7"},
				QueryParams: map[string][]string{"b": {"2", "1"}, "a": {"x"}},
			})...)
			l.Info(ctx, "response", b.BuildHTTPResponseFields(logging.HTTPResponseLogInput{
				EventAt: logTime(), Method: "POST", Path: "/items/:id", URI: "/items/7",
				Status: 404, Latency: 1500 * time.Microsecond, RequestID: "req-1",
			})...)
			l.Info(ctx, "sql", b.BuildSQLEndFields(logging.SQLFieldsEndInput{
				Layer: "infra", PkgName: "item", FuncName: "Find", SpanName: "infra.item.Find",
				EventAt: logTime(), Latency: 250 * time.Millisecond,
				Query: "SELECT id\n\tFROM items", Args: []any{1, "x"}, Err: verboseError{},
				ParentSpanID: "1112131415161718",
			})...)
			l.Info(ctx, "types",
				logging.Time("time", logTime()),
				logging.Float64("float64", 0.1),
				logging.Stacktrace(logging.InternalStackTraceKey, verboseError{}),
			)

			assert.Equal(t, testkit.ExpandModule(logCoreBuilderGolden), maskLogSource(rec.Render()))
		})

		t.Run("位置の属性はレベルや派生の仕方によらずログを出した行を指す", func(t *testing.T) {
			t.Parallel()

			l, ctx, rec := newRecordedLogger(t, logging.LevelDebug())
			at := map[string]map[string]string{}
			mark := func(route string, position map[string]string) string {
				at[route] = position

				return route
			}
			l.Debug(ctx, mark("debug", sourcePosition()))
			l.Info(ctx, mark("info", sourcePosition()))
			l.Warn(ctx, mark("warn", sourcePosition()))
			l.Error(ctx, mark("error", sourcePosition()))
			l.Named("component").Info(ctx, mark("named", sourcePosition()))
			infoThroughWrapper(ctx, l, mark("wrapper", sourcePosition()))

			records := strings.Split(rec.Render(), "\nscope=")
			routes := make([]string, 0, len(records))
			for _, record := range records {
				m := logSeverityBody.FindStringSubmatch(record)
				require.NotNil(t, m, record)
				require.Contains(t, at, m[2])
				attrs := logPosition.FindAllStringSubmatch(record, -1)
				require.Len(t, attrs, len(at[m[2]]), record)
				for _, attr := range attrs {
					assert.Equal(t, at[m[2]][attr[1]], attr[2], m[2])
				}
				routes = append(routes, m[1]+": "+m[2])
			}
			assert.Equal(t, []string{"5: debug", "9: info", "13: warn", "17: error", "9: named", "9: wrapper"}, routes)
		})

		t.Run("自動のstacktraceはログを出した関数から始まる", func(t *testing.T) {
			t.Parallel()

			l, ctx, rec := newRecordedLogger(t, logging.LevelInfo())
			pc, _, _, ok := runtime.Caller(0)
			require.True(t, ok)
			caller := runtime.FuncForPC(pc).Name()
			l.Error(ctx, "エラーの項目なし")
			l.Error(ctx, "エラーの項目あり", logging.Error(logging.ErrorKey, plainError("失敗")))

			got := logStackTop.FindAllStringSubmatch(rec.Render(), -1)
			require.Len(t, got, 2)
			assert.Equal(t, []string{"エラーの項目なし", "code", caller}, got[0][1:])
			assert.Equal(t, []string{"エラーの項目あり", "exception", caller}, got[1][1:])
		})

		t.Run("log無効なら nil を返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := newTestObsCfg(t, func(in *config.Loader) { in.Observability.LogsExporter = "" })
			lp := sdklog.NewLoggerProvider()

			core := NewLogCore(obsCfg, newTestAppCfg(t), lp)

			assert.Nil(t, core)
		})
	})
}
