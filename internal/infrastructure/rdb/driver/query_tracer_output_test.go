package driver

import (
	"context"
	_ "embed"
	"regexp"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/query_spans.golden
	querySpansGolden string
	//go:embed testdata/query_logs.golden
	queryLogsGolden string

	logLatency    = regexp.MustCompile(`(?m)^latency_ms=(.+)$`)
	logEventAt    = regexp.MustCompile(`(?m)^event_at="(.+)"$`)
	logCallerLine = regexp.MustCompile(`logging/logger\.go:\d+`)
	logStack      = regexp.MustCompile(`(?m)^stacktrace=\[".+"\]$`)
)

// queryOutput は、実 DB へ問い合わせた接続と、その span とログの記録です。
type queryOutput struct {
	db    DatabaseDriver
	spans *testkit.SpanRecorder
	logs  func() string
}

// newQueryOutput は、本番と同じ計装を結線した、接続を 1 本だけ持つ queryOutput を返します。
// 接続の確立は記録に含めません。
func newQueryOutput(t *testing.T, slowThreshold time.Duration) queryOutput {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.SlowQueryWarnThreshold = slowThreshold
		in.DBConnection.MaxConns = 1
	})
	dbCfg, obsCfg := config.NewDatabaseConfig(cfg), config.NewObservabilityConfig(cfg)
	spans := testkit.NewSpanRecorder(t)
	logger, logs := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(),
		observability.NewTraceExtractor(obsCfg), time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC))
	tracer := NewQueryTracer(dbCfg, obsCfg,
		observability.NewPgxTracer(spans.TracerProvider(), testkit.NewMetricRecorder(t).MeterProvider()),
		nil, logger, logging.NewTestLogFieldBuilder(t))

	db, err := NewTracedDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Ping(context.Background()))
	connected := len(logs())

	return queryOutput{db: db, spans: spans, logs: func() string {
		return logging.RenderJSONLog(t, logs()[connected:])
	}}
}

// hideMeasured は、began から今までに収まることを確かめたうえで、ログの実測の時刻と所要時間を伏せます。
func hideMeasured(t *testing.T, logs string, began time.Time) string {
	t.Helper()

	ended := time.Now()
	var total float64
	for _, m := range logLatency.FindAllStringSubmatch(logs, -1) {
		ms, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		assert.Positive(t, ms)
		total += ms
	}
	assert.LessOrEqual(t, total, float64(ended.Sub(began))/float64(time.Millisecond))
	for _, m := range logEventAt.FindAllStringSubmatch(logs, -1) {
		at, err := time.Parse(time.RFC3339Nano, m[1])
		require.NoError(t, err)
		assert.WithinRange(t, at, began, ended)
	}

	logs = logLatency.ReplaceAllString(logs, "latency_ms=<measured>")
	logs = logEventAt.ReplaceAllString(logs, `event_at="<measured>"`)
	logs = logStack.ReplaceAllString(logs, "stacktrace=<stack>")

	return logCallerLine.ReplaceAllString(logs, "logging/logger.go:<line>")
}

func TestQueryTracerOutput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続済みの問い合わせのspanとログが期待値と一致し互いのIDを指す", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Hour)
			began := time.Now()
			ctx, end := out.spans.StartSpan(context.Background(), "request")

			_, err := out.db.Exec(ctx, "SELECT 1")
			require.NoError(t, err)
			_, err = out.db.Exec(ctx, "SELECT $1::int", 42)
			require.NoError(t, err)
			_, err = out.db.Exec(ctx, "SELECT 1 FROM no_such_table_for_test")
			require.Error(t, err)
			end()

			assert.Equal(t, querySpansGolden, out.spans.Render())
			assert.Equal(t, queryLogsGolden, hideMeasured(t, out.spans.Relabel(out.logs()), began))
		})

		t.Run("採取しない親ならspanを作らずログは親のIDを指す", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Hour)
			ctx := testkit.WithUnsampledSpan(context.Background())
			traceID, spanID := testkit.SpanIDsOf(ctx)

			_, err := out.db.Exec(ctx, "SELECT 1")
			require.NoError(t, err)

			assert.Empty(t, out.spans.Render())
			logs := out.logs()
			assert.Contains(t, logs, "\ntrace_id=\""+traceID+"\"\nspan_id=\""+spanID+"\"\n")
			assert.Contains(t, logs, "\nparent_span_id=\""+spanID+"\"\n")
		})

		t.Run("親が無ければspanを作らずログにIDを載せない", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Hour)

			_, err := out.db.Exec(context.Background(), "SELECT 1")
			require.NoError(t, err)

			assert.Empty(t, out.spans.Render())
			logs := out.logs()
			assert.Contains(t, logs, "\nmsg=\"DB query completed\"\n")
			assert.NotContains(t, logs, "trace_id=")
			assert.NotContains(t, logs, "span_id=")
		})

		t.Run("閾値を超えた問い合わせは警告として出力する", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Millisecond)

			_, err := out.db.Exec(context.Background(), "SELECT pg_sleep(0.01)")
			require.NoError(t, err)

			logs := out.logs()
			assert.Contains(t, logs, "level=\"warn\"\n")
			assert.Contains(t, logs, "\nmsg=\"DB slow query\"\n")
		})
	})
}
