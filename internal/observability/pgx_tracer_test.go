package observability

import (
	"context"
	_ "embed"
	"testing"

	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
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

			ctx := tracer.TraceQueryStart(context.Background(), nil, start)
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
			ctx = tracer.TraceQueryStart(context.Background(), nil, start)
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: xerrors.New("query failed")})

			assert.Equal(t, pgxTracerMetricsGolden, rec.Render(t, "db.client.operation.duration"))
		})
	})
}
