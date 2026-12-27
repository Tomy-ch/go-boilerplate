package metrics_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/embedded"
	metricnoop "go.opentelemetry.io/otel/metric/noop"

	"go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"
)

//go:embed testdata/worker_metrics.golden
var workerMetricsGolden string

// errMeter は、failingMeter が Int64Counter 生成で返す注入エラーです。
var errMeter = xerrors.New("int64 counter creation failed")

// errHistogram は、histogramFailingMeter が Float64Histogram 生成で返す注入エラーです。
var errHistogram = xerrors.New("float64 histogram creation failed")

// errUpDownCounter は、upDownCounterFailingMeter が Int64UpDownCounter 生成で返す注入エラーです。
var errUpDownCounter = xerrors.New("int64 up down counter creation failed")

// failingMeterProvider は、Int64Counter 生成に失敗する Meter を返す MeterProvider スタブです。
type failingMeterProvider struct{ embedded.MeterProvider }

// failingMeter は、Int64Counter 生成のみエラーを返す Meter スタブです。
// NewWorkerMetrics は最初に Int64Counter を呼ぶため、ここでエラーを注入すれば生成失敗経路を通せます。
type failingMeter struct{ metric.Meter }

// histogramFailingMeterProvider は、Float64Histogram 生成のみに失敗する Meter を返す MeterProvider スタブです。
type histogramFailingMeterProvider struct{ embedded.MeterProvider }

// histogramFailingMeter は、Counter 生成は no-op へ委譲しつつ Float64Histogram のみエラーを返す Meter スタブです。
// NewWorkerMetrics は Counter 群の後に Histogram を生成するため、histogram 生成失敗経路を選択的に通せます。
type histogramFailingMeter struct{ metric.Meter }

// upDownCounterFailingMeterProvider は、Int64UpDownCounter 生成のみに失敗する Meter を返す MeterProvider スタブです。
type upDownCounterFailingMeterProvider struct{ embedded.MeterProvider }

// upDownCounterFailingMeter は、Counter/Histogram 生成は no-op へ委譲しつつ Int64UpDownCounter のみエラーを返す Meter スタブです。
// NewWorkerMetrics は最後に UpDownCounter を生成するため、その生成失敗経路を選択的に通せます。
type upDownCounterFailingMeter struct{ metric.Meter }

func (failingMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter { return failingMeter{} }

func (failingMeter) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, errMeter
}

func (histogramFailingMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter {
	return histogramFailingMeter{Meter: metricnoop.NewMeterProvider().Meter("")}
}

func (histogramFailingMeter) Float64Histogram(
	string, ...metric.Float64HistogramOption,
) (metric.Float64Histogram, error) {
	return nil, errHistogram
}

func (upDownCounterFailingMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter {
	return upDownCounterFailingMeter{Meter: metricnoop.NewMeterProvider().Meter("")}
}

func (upDownCounterFailingMeter) Int64UpDownCounter(
	string, ...metric.Int64UpDownCounterOption,
) (metric.Int64UpDownCounter, error) {
	return nil, errUpDownCounter
}

func TestNewWorkerMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と計上した値が期待値のファイルと一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			rec := testkit.NewMetricRecorder(t)
			wm, err := metrics.NewWorkerMetrics(rec.MeterProvider())
			require.NoError(t, err)

			wm.Received(ctx, 3)
			wm.Processed(ctx)
			wm.Processed(ctx)
			wm.Failed(ctx)
			wm.Retried(ctx)
			wm.DLQ(ctx)
			wm.PollError(ctx)
			wm.ExtendError(ctx)
			wm.RecordLatencyMs(ctx, 12.5)
			wm.RecordLatencyMs(ctx, 700)
			wm.InFlightAdd(ctx, 2)
			wm.InFlightAdd(ctx, -1)

			assert.Equal(t, testkit.ExpandModule(workerMetricsGolden), rec.Render(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			wm, err := metrics.NewWorkerMetrics(failingMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, wm)
		})

		t.Run("histogram 生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			wm, err := metrics.NewWorkerMetrics(histogramFailingMeterProvider{})

			require.ErrorIs(t, err, errHistogram)
			assert.Nil(t, wm)
		})

		t.Run("upDownCounter 生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			wm, err := metrics.NewWorkerMetrics(upDownCounterFailingMeterProvider{})

			require.ErrorIs(t, err, errUpDownCounter)
			assert.Nil(t, wm)
		})
	})
}

// newRecordedWorkerMetrics は、計上した点を読み出せる WorkerMetrics を返します。
func newRecordedWorkerMetrics(t *testing.T) (*metrics.WorkerMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	wm, err := metrics.NewWorkerMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return wm, rec
}

func TestWorkerMetrics_Received(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.received のみへ引数の件数を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.Received(context.Background(), 5)

			assert.Equal(t, `worker.received
  {} value=5
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_Processed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.processed のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.Processed(context.Background())

			assert.Equal(t, `worker.processed
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_Failed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.failed のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.Failed(context.Background())

			assert.Equal(t, `worker.failed
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_Retried(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.retried のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.Retried(context.Background())

			assert.Equal(t, `worker.retried
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_DLQ(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.dlq のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.DLQ(context.Background())

			assert.Equal(t, `worker.dlq
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_PollError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.poll_errors のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.PollError(context.Background())

			assert.Equal(t, `worker.poll_errors
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_ExtendError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.extend_errors のみへ 1 を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.ExtendError(context.Background())

			assert.Equal(t, `worker.extend_errors
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_RecordLatencyMs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.processing_latency_ms のみへ処理時間を histogram として記録する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.RecordLatencyMs(context.Background(), 12.5)
			wm.RecordLatencyMs(context.Background(), 7.5)

			assert.Equal(t, `worker.processing_latency_ms
  {} count=2 sum=20 min=7.5 max=12.5
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestWorkerMetrics_InFlightAdd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker.in_flight のみへ delta を加算する", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.InFlightAdd(context.Background(), 3)

			assert.Equal(t, `worker.in_flight
  {} value=3
`, metrics.RenderPoints(t, rec))
		})

		t.Run("負の delta で減算できる", func(t *testing.T) {
			t.Parallel()

			wm, rec := newRecordedWorkerMetrics(t)

			wm.InFlightAdd(context.Background(), 3)
			wm.InFlightAdd(context.Background(), -2)

			assert.Equal(t, `worker.in_flight
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}
