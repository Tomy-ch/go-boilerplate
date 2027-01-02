package metrics_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/embedded"

	"go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
)

//go:embed testdata/outbox_metrics.golden
var outboxMetricsGolden string

// failingGaugeMeterProvider は、Int64Gauge 生成に失敗する Meter を返す MeterProvider スタブです。
// NewOutboxMetrics は最初に Int64Gauge(lag_seconds) を呼ぶため、ここでエラーを注入すれば生成失敗経路を通せます。
type failingGaugeMeterProvider struct{ embedded.MeterProvider }

// failingGaugeMeter は、Int64Gauge 生成のみエラーを返す Meter スタブです。
type failingGaugeMeter struct{ metric.Meter }

func (failingGaugeMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter {
	return failingGaugeMeter{}
}

func (failingGaugeMeter) Int64Gauge(string, ...metric.Int64GaugeOption) (metric.Int64Gauge, error) {
	return nil, errMeter
}

func TestNewOutboxMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と計上した値が期待値のファイルと一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			rec := testkit.NewMetricRecorder(t)
			om, err := metrics.NewOutboxMetrics(rec.MeterProvider())
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "broker", 42)
			om.IncDead(ctx, "broker")
			om.SetBlockedStreams(ctx, "broker", 3)

			assert.Equal(t, testkit.ExpandModule(outboxMetricsGolden), rec.Render(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			om, err := metrics.NewOutboxMetrics(failingGaugeMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, om)
		})
	})
}

func newRecordedOutboxMetrics(t *testing.T) (*metrics.OutboxMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	om, err := metrics.NewOutboxMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return om, rec
}

func TestOutboxMetrics_IncDead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.dead のみへ channel を付与して 1 加算する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.IncDead(context.Background(), "http")

			assert.Equal(t, `outbox.dead
  {channel=STRING:"http"} value=1
`, metrics.RenderPoints(t, rec))
		})

		t.Run("複数回の計上は累積する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.IncDead(context.Background(), "http")
			om.IncDead(context.Background(), "http")
			om.IncDead(context.Background(), "http")

			assert.Equal(t, `outbox.dead
  {channel=STRING:"http"} value=3
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestOutboxMetrics_SetLagSeconds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.lag_seconds のみへ channel を付与して値を記録する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetLagSeconds(context.Background(), "http", 42)

			assert.Equal(t, `outbox.lag_seconds
  {channel=STRING:"http"} value=42
`, metrics.RenderPoints(t, rec))
		})

		t.Run("後の記録で上書きされ累積しない", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetLagSeconds(context.Background(), "http", 42)
			om.SetLagSeconds(context.Background(), "http", 0)

			assert.Equal(t, `outbox.lag_seconds
  {channel=STRING:"http"} value=0
`, metrics.RenderPoints(t, rec))
		})

		t.Run("チャネルごとに独立した系列として記録する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetLagSeconds(context.Background(), "http", 42)
			om.SetLagSeconds(context.Background(), "realtime", 7)

			assert.Equal(t, `outbox.lag_seconds
  {channel=STRING:"http"} value=42
  {channel=STRING:"realtime"} value=7
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestOutboxMetrics_SetBlockedStreams(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.blocked_streams のみへ channel を付与して値を記録する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetBlockedStreams(context.Background(), "realtime", 2)

			assert.Equal(t, `outbox.blocked_streams
  {channel=STRING:"realtime"} value=2
`, metrics.RenderPoints(t, rec))
		})

		t.Run("後の記録で上書きされ累積しない", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetBlockedStreams(context.Background(), "realtime", 2)
			om.SetBlockedStreams(context.Background(), "realtime", 0)

			assert.Equal(t, `outbox.blocked_streams
  {channel=STRING:"realtime"} value=0
`, metrics.RenderPoints(t, rec))
		})

		t.Run("チャネルごとに独立した系列として記録する", func(t *testing.T) {
			t.Parallel()

			om, rec := newRecordedOutboxMetrics(t)

			om.SetBlockedStreams(context.Background(), "http", 1)
			om.SetBlockedStreams(context.Background(), "realtime", 2)

			assert.Equal(t, `outbox.blocked_streams
  {channel=STRING:"http"} value=1
  {channel=STRING:"realtime"} value=2
`, metrics.RenderPoints(t, rec))
		})
	})
}
