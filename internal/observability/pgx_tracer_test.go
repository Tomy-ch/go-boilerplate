package observability

import (
	"context"
	_ "embed"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

//go:embed testdata/pgx_tracer_metrics.golden
var pgxTracerMetricsGolden string

func TestNewPgxTracer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("provider を注入した otelpgx トレーサーを返す", func(t *testing.T) {
			t.Parallel()

			tracer := NewPgxTracer(noop.NewTracerProvider(), sdkmetric.NewMeterProvider())
			assert.NotNil(t, tracer)
		})

		t.Run("注入した MeterProvider へ所要時間とエラー数を計上する", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewMetricRecorder(t)
			tracer := NewPgxTracer(noop.NewTracerProvider(), rec.MeterProvider())
			start := pgx.TraceQueryStartData{SQL: "SELECT 1"}
			began := time.Now()

			ctx := tracer.TraceQueryStart(context.Background(), nil, start)
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
			ctx = tracer.TraceQueryStart(context.Background(), nil, start)
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: xerrors.New("query failed")})

			elapsed := time.Since(began).Seconds()

			sum := rec.HistogramSum(t, "db.client.operation.duration")
			assert.Positive(t, sum)
			assert.LessOrEqual(t, sum, elapsed)
			assert.Equal(t, pgxTracerMetricsGolden, rec.Render(t, "db.client.operation.duration"))
		})

		t.Run("spanの属性に接続情報とクエリの引数を載せない", func(t *testing.T) {
			t.Parallel()

			exporter := &spanRecorder{}
			tp := sdktrace.NewTracerProvider(
				sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSyncer(exporter),
			)
			tracer := NewPgxTracer(tp, sdkmetric.NewMeterProvider())
			connCfg, err := pgx.ParseConfig("postgres://conn-user@conn-host:5432/conn-db")
			require.NoError(t, err)
			parent, parentSpan := tp.Tracer("test").Start(context.Background(), "parent")
			defer parentSpan.End()

			ctx := tracer.TraceConnectStart(parent, pgx.TraceConnectStartData{ConnConfig: connCfg})
			tracer.TraceConnectEnd(ctx, pgx.TraceConnectEndData{})
			ctx = tracer.TraceQueryStart(parent, nil, pgx.TraceQueryStartData{SQL: "SELECT $1", Args: []any{"query-arg"}})
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})

			require.Len(t, exporter.spans, 2)
			for _, s := range exporter.spans {
				attrs := fmt.Sprint(s.Attributes())
				assert.NotContains(t, attrs, "conn-")
				assert.NotContains(t, attrs, "server.")
				assert.NotContains(t, attrs, "query-arg")
			}
		})
	})
}
