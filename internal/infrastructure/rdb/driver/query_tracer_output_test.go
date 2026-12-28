package driver

import (
	"context"
	"database/sql"
	_ "embed"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/provider"
	"go-boilerplate/internal/observability/testkit"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/query_spans.golden
	querySpansGolden string
	//go:embed testdata/query_logs.golden
	queryLogsGolden string
	//go:embed testdata/transaction_spans.golden
	transactionSpansGolden string

	logLatency    = regexp.MustCompile(`(?m)^latency_ms=(.+)$`)
	logEventAt    = regexp.MustCompile(`(?m)^event_at="(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(Z|[+-]\d{2}:\d{2}))"$`)
	logCallerLine = regexp.MustCompile(`(?m)^(caller="driver/query_tracer\.go:)\d+"$`)
	logQuery      = regexp.MustCompile(`(?s)\nspan_id="([^"]+)".*?\nraw_query="([^"]*)"`)
	logStack      = regexp.MustCompile(`(?m)^stacktrace=\[".+"\]$`)
)

type queryOutput struct {
	db       DatabaseDriver
	logger   logging.Logger
	dbCfg    config.DatabaseConfig
	spans    *testkit.SpanRecorder
	logs     func() string
	exported *testkit.LogRecorder
}

// newQueryOutput は、初期接続までのログを除いた queryOutput を返します。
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
	exported := testkit.NewLogRecorder(t)
	logger = logging.WithCore(logger, provider.NewLogCore(obsCfg, config.NewApplicationConfig(cfg), exported.LoggerProvider()))
	tracer := NewQueryTracer(dbCfg, obsCfg,
		observability.NewPgxTracer(spans.TracerProvider(), testkit.NewMetricRecorder(t).MeterProvider()),
		nil, logger, logging.NewTestLogFieldBuilder(t))

	db, err := NewTracedDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Ping(context.Background()))
	connected := len(logs())

	return queryOutput{db: db, logger: logger, dbCfg: dbCfg, spans: spans, exported: exported, logs: func() string {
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
	events := logEventAt.FindAllStringSubmatch(logs, -1)
	require.NotEmpty(t, events)
	require.Len(t, events, strings.Count(logs, "\nevent_at="))
	for _, m := range events {
		at, err := time.Parse(time.RFC3339Nano, m[1])
		require.NoError(t, err)
		assert.WithinRange(t, at, began, ended)
		assert.Equal(t, at.In(began.Location()).Format("Z07:00"), m[2])
	}

	logs = logLatency.ReplaceAllString(logs, "latency_ms=<measured>")
	logs = logEventAt.ReplaceAllString(logs, `event_at="<measured>"`)
	logs = logStack.ReplaceAllString(logs, "stacktrace=<stack>")

	return logCallerLine.ReplaceAllString(logs, `${1}<line>"`)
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
			began := time.Now()

			_, err := out.db.Exec(context.Background(), "SELECT pg_sleep(0.01)")
			require.NoError(t, err)

			logs := out.logs()
			assert.Contains(t, logs, "level=\"warn\"\n")
			assert.Contains(t, logs, "\nmsg=\"DB slow query\"\n")
			hideMeasured(t, logs, began)
			latency := logLatency.FindStringSubmatch(logs)
			require.Len(t, latency, 2)
			ms, err := strconv.ParseFloat(latency[1], 64)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, ms, 10.0)
		})

		t.Run("閾値が0なら遅い問い合わせも警告にしない", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, 0)

			_, err := out.db.Exec(context.Background(), "SELECT pg_sleep(0.01)")
			require.NoError(t, err)

			logs := out.logs()
			assert.Contains(t, logs, "level=\"info\"\n")
			assert.Contains(t, logs, "\nmsg=\"DB query completed\"\n")
		})

		t.Run("トランザクションの開始から終了までと行の読み取りのspanが期待値と一致する", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Hour)
			ctx, end := out.spans.StartSpan(context.Background(), "request")
			manager := NewTransactionManager(out.db, out.dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
			unfinished := func() int { return strings.Count(out.spans.Render(), " unfinished\n") }

			require.NoError(t, manager.Do(ctx, func(ctx context.Context) error {
				var got int
				require.ErrorIs(t, New(ctx, out.db).QueryRow(ctx, "SELECT 1 WHERE false").Scan(&got), pgx.ErrNoRows)

				return nil
			}))
			require.ErrorIs(t, manager.Do(ctx, func(ctx context.Context) error {
				func() {
					tx, ok := ctx.Value(txKey{}).(*sql.Tx)
					require.True(t, ok)
					rows, err := tx.QueryContext(ctx, "SELECT generate_series(1, 2)")
					require.NoError(t, err)
					defer func() { require.NoError(t, rows.Close()) }()
					require.True(t, rows.Next())
					require.NoError(t, rows.Err())
					assert.Equal(t, 2, unfinished())
				}()
				assert.Equal(t, 1, unfinished())

				return apperror.ErrInternal
			}), apperror.ErrInternal)
			end()

			assert.Equal(t, transactionSpansGolden, out.spans.Render())
			matches := logQuery.FindAllStringSubmatch(out.spans.Relabel(out.logs()), -1)
			logged := make([]string, 0, len(matches))
			for _, m := range matches {
				logged = append(logged, m[1]+" "+m[2])
			}
			assert.Equal(t, []string{
				"1.2 begin", "1.3 SELECT 1 WHERE false", "1.4 commit",
				"1.6 begin", "1.7 SELECT generate_series(1, 2)", "1.8 rollback",
			}, logged)
		})

		t.Run("橋渡しの問い合わせのspanは、行を読む前に終わる", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Hour)
			ctx, end := out.spans.StartSpan(context.Background(), "request")
			defer end()
			manager := NewTransactionManager(out.db, out.dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))

			require.NoError(t, manager.Do(ctx, func(ctx context.Context) error {
				rows, err := New(ctx, out.db).Query(ctx, "SELECT generate_series(1, 2)")
				require.NoError(t, err)
				defer rows.Close()
				require.True(t, rows.Next())
				spans := out.spans.Render()
				assert.Equal(t, 1, strings.Count(spans, " unfinished\n"))
				assert.Contains(t, spans, "db.query.text=STRING:\"SELECT generate_series(1, 2)\"\n")
				assert.Contains(t, spans, "pgx.rows_affected=INT64:\"2\"\n")

				return rows.Err()
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閾値を超えて失敗した問い合わせは警告でなくエラーとして出力する", func(t *testing.T) {
			t.Parallel()

			out := newQueryOutput(t, time.Nanosecond)

			_, err := out.db.Exec(context.Background(), "SELECT 1 FROM no_such_table_for_test")
			require.Error(t, err)

			logs := out.logs()
			assert.Contains(t, logs, "level=\"error\"\n")
			assert.Contains(t, logs, "\nmsg=\"DB query failed\"\n")
			assert.NotContains(t, logs, "DB slow query")
		})

		t.Run("渡した値は失敗の種類によらずspanにもログにも正規化したエラーにも出ない", func(t *testing.T) {
			t.Parallel()

			const text, number = "valuemark", "987654321012"
			out := newQueryOutput(t, time.Hour)
			ctx, end := out.spans.StartSpan(context.Background(), "request")
			_, err := out.db.Exec(ctx, "CREATE TEMP TABLE value_check (v text CONSTRAINT value_check_length CHECK (length(v) < 3))")
			require.NoError(t, err)

			_, invalid := out.db.Exec(ctx, "SELECT $1::text::int", text)
			_, outOfRange := out.db.Exec(ctx, "SELECT $1::text::int", number)
			_, unencodable := out.db.Exec(ctx, "SELECT $1::int4", int64(987654321012))
			_, violated := out.db.Exec(ctx, "INSERT INTO value_check (v) VALUES ($1)", text)
			end()

			require.ErrorContains(t, invalid, text)
			require.ErrorContains(t, outOfRange, number)
			require.ErrorContains(t, unencodable, number)
			var pgErr *pgconn.PgError
			require.True(t, xerrors.As(violated, &pgErr))
			require.Contains(t, pgErr.Detail, text)
			queryLogs, queryExported := len(out.logs()), len(out.exported.Render())
			for _, failure := range []error{invalid, outOfRange, unencodable, violated} {
				out.logger.Error(ctx, "normalized", logging.Error(logging.ErrorKey, pgerror.NormalizeError(failure)))
			}

			spans, logs, exported := out.spans.Render(), out.logs(), out.exported.Render()
			for _, output := range []string{
				spans, logs, exported,
				xerrors.StackTrace(pgerror.NormalizeError(invalid)),
				xerrors.StackTrace(pgerror.NormalizeError(outOfRange)),
				xerrors.StackTrace(pgerror.NormalizeError(unencodable)),
				xerrors.StackTrace(pgerror.NormalizeError(violated)),
			} {
				assert.NotContains(t, output, text)
				assert.NotContains(t, output, number)
			}
			normalizedLogs, normalizedExported := logs[queryLogs:], exported[queryExported:]
			assert.Equal(t, 4, strings.Count(normalizedLogs, "\nerror="))
			assert.Equal(t, 4, strings.Count(normalizedExported, "exception.message="))
			for _, output := range []string{spans, logs[:queryLogs], exported[:queryExported], normalizedLogs, normalizedExported} {
				assert.Contains(t, output, "ERROR (SQLSTATE 22P02)")
				assert.Contains(t, output, "ERROR (SQLSTATE 22003)")
				assert.Contains(t, output, "failed to encode args[0]")
				assert.Contains(t, output, "ERROR (SQLSTATE 23514) table=value_check constraint=value_check_length")
			}
		})
	})
}
