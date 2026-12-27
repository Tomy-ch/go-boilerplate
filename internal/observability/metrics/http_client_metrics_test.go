package metrics_test

import (
	"context"
	_ "embed"
	"testing"

	"go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
)

//go:embed testdata/http_client_metrics.golden
var httpClientMetricsGolden string

func TestNewHTTPClientMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と計上した値が期待値のファイルと一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			rec := testkit.NewMetricRecorder(t)
			hm, err := metrics.NewHTTPClientMetrics(rec.MeterProvider())
			require.NoError(t, err)

			hm.RecordRequest(ctx, "pay", "2xx")
			hm.RecordRequest(ctx, "pay", "2xx")
			hm.RecordRequest(ctx, "pay", "5xx")
			hm.RecordRequest(ctx, "mail", "2xx")
			hm.RecordError(ctx, "pay", "timeout")
			hm.RecordRetry(ctx, "pay")
			hm.RecordLatencyMs(ctx, "pay", 7.25)
			hm.InFlightAdd(ctx, "pay", 1)
			hm.SetBreakerState(ctx, "pay", 2)

			assert.Equal(t, testkit.ExpandModule(httpClientMetricsGolden), rec.Render(t))
		})

		t.Run("MeterProviderから計装一式を生成できる", func(t *testing.T) {
			t.Parallel()

			hm, err := metrics.NewHTTPClientMetrics(metricnoop.NewMeterProvider())
			require.NoError(t, err)
			assert.NotNil(t, hm)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			hm, err := metrics.NewHTTPClientMetrics(failingMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, hm)
		})
	})
}

// newRecordedHTTPClientMetrics は、計上した点を読み出せる HTTPClientMetrics を返します。
func newRecordedHTTPClientMetrics(t *testing.T) (*metrics.HTTPClientMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	hm, err := metrics.NewHTTPClientMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return hm, rec
}

func TestHTTPClientMetrics_RecordRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.requests へ downstream と status_class を付与して計上する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordRequest(context.Background(), "outbox", "2xx")

			assert.Equal(t, `httpclient.requests
  {downstream=STRING:"outbox" status_class=STRING:"2xx"} value=1
`, metrics.RenderPoints(t, rec))
		})

		t.Run("status_class 違いは別系列として計上する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordRequest(context.Background(), "outbox", "2xx")
			hm.RecordRequest(context.Background(), "outbox", "5xx")

			assert.Equal(t, `httpclient.requests
  {downstream=STRING:"outbox" status_class=STRING:"2xx"} value=1
  {downstream=STRING:"outbox" status_class=STRING:"5xx"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestHTTPClientMetrics_RecordError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.errors へ downstream と reason を付与して計上する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordError(context.Background(), "outbox", "transport")

			assert.Equal(t, `httpclient.errors
  {downstream=STRING:"outbox" reason=STRING:"transport"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestHTTPClientMetrics_RecordRetry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.retries へ downstream を付与して計上する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordRetry(context.Background(), "outbox")

			assert.Equal(t, `httpclient.retries
  {downstream=STRING:"outbox"} value=1
`, metrics.RenderPoints(t, rec))
		})

		t.Run("複数回のリトライは累積する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordRetry(context.Background(), "outbox")
			hm.RecordRetry(context.Background(), "outbox")

			assert.Equal(t, `httpclient.retries
  {downstream=STRING:"outbox"} value=2
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestHTTPClientMetrics_RecordLatencyMs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.request_latency_ms へ downstream を付与して所要時間を記録する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.RecordLatencyMs(context.Background(), "outbox", 12.5)

			assert.Equal(t, `httpclient.request_latency_ms
  {downstream=STRING:"outbox"} count=1 sum=12.5 min=12.5 max=12.5
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestHTTPClientMetrics_InFlightAdd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.in_flight へ downstream を付与して delta を加算する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.InFlightAdd(context.Background(), "outbox", 3)

			assert.Equal(t, `httpclient.in_flight
  {downstream=STRING:"outbox"} value=3
`, metrics.RenderPoints(t, rec))
		})

		t.Run("負の delta で減算できる", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.InFlightAdd(context.Background(), "outbox", 3)
			hm.InFlightAdd(context.Background(), "outbox", -1)

			assert.Equal(t, `httpclient.in_flight
  {downstream=STRING:"outbox"} value=2
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestHTTPClientMetrics_SetBreakerState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient.breaker_state へ downstream を付与して状態値を記録する", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.SetBreakerState(context.Background(), "outbox", 2)

			assert.Equal(t, `httpclient.breaker_state
  {downstream=STRING:"outbox"} value=2
`, metrics.RenderPoints(t, rec))
		})

		t.Run("後の記録で状態が上書きされ累積しない", func(t *testing.T) {
			t.Parallel()

			hm, rec := newRecordedHTTPClientMetrics(t)

			hm.SetBreakerState(context.Background(), "outbox", 2)
			hm.SetBreakerState(context.Background(), "outbox", 0)

			assert.Equal(t, `httpclient.breaker_state
  {downstream=STRING:"outbox"} value=0
`, metrics.RenderPoints(t, rec))
		})
	})
}
