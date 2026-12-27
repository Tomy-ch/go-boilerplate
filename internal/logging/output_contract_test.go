package logging_test

import (
	"context"
	_ "embed"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/logging"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/fields.golden
	fieldsGolden string
	//go:embed testdata/builder.golden
	builderGolden string

	callerLine = regexp.MustCompile(`(?m)^(caller="logging/output_contract_test\.go:)\d+"$`)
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

// contractTime は、出力の時刻と時間帯を固定するための時刻です。
func contractTime() time.Time {
	return time.Date(2026, time.January, 2, 3, 4, 5, 678_900_000, time.FixedZone("JST", 9*60*60))
}

// correlate は、常に同じ相関 ID を返す TraceExtractor です。
func correlate(context.Context) (string, string, bool) {
	return "0102030405060708090a0b0c0d0e0f10", "0102030405060708", true
}

func errorThroughWrapper(ctx context.Context, l logging.Logger) { l.CallerSkip(1).Error(ctx, "stack") }

// renderContract は、出力を期待値と比べる形へ描画します。ログを出した行の番号だけを伏せます。
func renderContract(t *testing.T, out string) string {
	t.Helper()

	return callerLine.ReplaceAllString(logging.RenderJSONLog(t, out), `${1}<line>"`)
}

func TestLoggerOutputContract(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全種類のFieldと相関IDのJSON出力が期待値と一致する", func(t *testing.T) {
			t.Parallel()

			l, out := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), correlate, contractTime())
			n := 1
			pointer := logging.Any("pointer", &n)
			n = 2

			l.Named("parent").Named("child").Info(ctx, "全種類",
				logging.String("string", "値\n<&>"),
				logging.Strings("strings", []string{"b", "a"}),
				logging.Strings("strings_nil", nil),
				logging.Int("int", -1),
				logging.Int64("int64", math.MaxInt64),
				logging.Float64("float64", 0.1),
				logging.Bool("bool", false),
				logging.Time("time", contractTime()),
				logging.DurationMs("duration_ms", 1_234_567*time.Nanosecond),
				logging.Error("error", plainError("失敗")),
				logging.Error("error_nil", nil),
				logging.Any("any", map[string]any{"b": 1, "a": "x"}),
				logging.Any("any_nil", nil),
				pointer,
				logging.Any("any_time", contractTime()),
				logging.Any("any_duration", 1500*time.Millisecond),
				logging.Any("any_stringer", time.January),
				logging.Any("any_error", verboseError{}),
				logging.Any("any_bytes", []byte("ab")),
				logging.Any("any_uint8", uint8(7)),
				logging.Error("error_rich", verboseError{}),
				logging.Stacktrace("stacktrace_explicit", verboseError{}),
				&logging.Field{},
				logging.String("string", "重複"),
			)

			assert.Equal(t, fieldsGolden, renderContract(t, out()))
		})

		t.Run("HTTPとSQLの項目のJSON出力が期待値と一致する", func(t *testing.T) {
			t.Parallel()

			l, out := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, contractTime())
			b := logging.NewTestLogFieldBuilder(t)

			l.Info(ctx, "request", b.BuildHTTPRequestFields(logging.HTTPRequestLogInput{
				EventType: logging.EventTypeStart, EventAt: contractTime(),
				Method: "POST", Path: "/items/:id", URI: "/items/7?b=2&b=1&a=x", RemoteIP: "192.0.2.1",
				Host: "example.com", Scheme: "https", Proto: "HTTP/1.1", UserAgent: "agent/1.0",
				ContentType: "application/json", ContentLength: 42,
				PathParams:  map[string]string{"id": "7"},
				QueryParams: map[string][]string{"b": {"2", "1"}, "a": {"x"}},
			})...)
			l.Warn(ctx, "response", b.BuildHTTPResponseFields(logging.HTTPResponseLogInput{
				EventAt: contractTime(), Method: "POST", Path: "/items/:id", URI: "/items/7",
				Status: 404, Latency: 1500 * time.Microsecond, RequestID: "req-1",
			})...)
			l.Debug(ctx, "sql", b.BuildSQLEndFields(logging.SQLFieldsEndInput{
				Layer: "infra", PkgName: "item", FuncName: "Find", SpanName: "infra.item.Find",
				EventAt: contractTime(), Latency: 250 * time.Millisecond,
				Query: "SELECT id\n\tFROM items", Args: []any{1, "x"}, Err: plainError("失敗"),
				ParentSpanID: "1112131415161718",
			})...)
			l.Debug(ctx, "sql", b.BuildSQLEndFields(logging.SQLFieldsEndInput{
				EventAt: contractTime(), Query: "SELECT 1",
			})...)

			assert.Equal(t, builderGolden, renderContract(t, out()))
		})

		t.Run("自動で付くstacktraceは項目の後ろにログを出した関数から始まる行の配列で出る", func(t *testing.T) {
			t.Parallel()

			l, out := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, contractTime())
			l.Error(ctx, "stack", logging.String("key", "value"))

			lines := strings.Split(renderContract(t, out()), "\n")
			require.Len(t, lines, 8)
			assert.Equal(t, `key="value"`, lines[4])
			assert.True(t, strings.HasPrefix(lines[5],
				`stacktrace=["go-boilerplate/internal/logging_test.TestLoggerOutputContract.`), lines[5])
			assert.Equal(t, "---", lines[6])
		})

		t.Run("包みの段数を渡すと自動で付くstacktraceも包みを呼んだ関数から始まる", func(t *testing.T) {
			t.Parallel()

			l, out := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, contractTime())
			pc, file, line, ok := runtime.Caller(0)
			require.True(t, ok)
			errorThroughWrapper(ctx, l)

			rendered := logging.RenderJSONLog(t, out())
			assert.Contains(t, rendered, fmt.Sprintf("caller=\"logging/output_contract_test.go:%d\"\n", line+2))
			assert.Contains(t, rendered, fmt.Sprintf("\nstacktrace=[%q,\"%s:%d\"", runtime.FuncForPC(pc).Name(), file, line+2))
		})

		t.Run("無効なレベルは何も出さず相関IDの抽出も項目の変換も行わない", func(t *testing.T) {
			t.Parallel()

			called := false
			extract := func(context.Context) (string, string, bool) {
				called = true

				return "", "", false
			}
			l, out := logging.NewJSONTestLogger(t, logging.LevelWarn(), logging.LevelError(), extract, contractTime())
			l.Debug(ctx, "debug")
			l.Info(ctx, "info", nil)

			assert.Empty(t, out())
			assert.False(t, called)
		})
	})
}
