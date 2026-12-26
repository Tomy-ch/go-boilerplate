package testkit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// latencySample は、比較の感度を確かめるために一部だけを変えて計上する 1 件の計測です。
type latencySample struct {
	name   string
	unit   string
	value  float64
	method string
	route  string
}

// renderLatency は、sample を 1 件計上した結果の描画を返します。
func renderLatency(t *testing.T, sample latencySample, measured ...string) string {
	t.Helper()

	rec := NewMetricRecorder(t)
	h, err := rec.MeterProvider().Meter("scope").Float64Histogram(sample.name,
		metric.WithUnit(sample.unit), metric.WithExplicitBucketBoundaries(1, 100))
	require.NoError(t, err)
	h.Record(context.Background(), sample.value, metric.WithAttributes(
		attribute.String("method", sample.method), attribute.String("route", sample.route),
	))

	return rec.Render(t, measured...)
}

func TestNewMetricRecorder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も計上していなければ空の描画になる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, NewMetricRecorder(t).Render(t))
		})
	})
}

func TestMetricRecorder_MeterProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返した MeterProvider への計上が描画に現れる", func(t *testing.T) {
			t.Parallel()

			rec := NewMetricRecorder(t)
			c, err := rec.MeterProvider().Meter("scope").Int64Counter("count")
			require.NoError(t, err)
			c.Add(context.Background(), 2)

			assert.Equal(t, "scope count Sum[int64] monotonic=true CumulativeTemporality unit=\"\" desc=\"\"\n"+
				"  {} value=2\n", rec.Render(t))
		})
	})
}

func TestMetricRecorder_Render(t *testing.T) {
	t.Parallel()

	base := latencySample{name: "latency", unit: "ms", value: 12.5, method: "GET", route: "POST"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ計上なら同じ描画になる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, renderLatency(t, base), renderLatency(t, base))
		})

		t.Run("実測値に指定したhistogramは件数と境界を残して値を伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "scope latency Histogram[float64] CumulativeTemporality unit=\"ms\" desc=\"\"\n"+
				"  {method=STRING:\"GET\" route=STRING:\"POST\"} count=1 bounds=[1 100] <measured>\n",
				renderLatency(t, base, "latency"))
		})

		t.Run("名前の変更を差分として示す", func(t *testing.T) {
			t.Parallel()

			changed := base
			changed.name = "duration"
			assert.NotEqual(t, renderLatency(t, base), renderLatency(t, changed))
		})

		t.Run("ラベルの値の入れ替わりを差分として示す", func(t *testing.T) {
			t.Parallel()

			changed := base
			changed.method, changed.route = base.route, base.method
			assert.NotEqual(t, renderLatency(t, base), renderLatency(t, changed))
		})

		t.Run("ミリ秒から秒への変更を差分として示す", func(t *testing.T) {
			t.Parallel()

			changed := base
			changed.unit, changed.value = "s", 0.0125
			assert.NotEqual(t, renderLatency(t, base), renderLatency(t, changed))
		})

		t.Run("同じbucketに入る小数の切り捨てを差分として示す", func(t *testing.T) {
			t.Parallel()

			changed := base
			changed.value = 12
			assert.NotEqual(t, renderLatency(t, base), renderLatency(t, changed))
		})
	})
}

func Test_renderMetric(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("データポイントをラベルの順に並べる", func(t *testing.T) {
			t.Parallel()

			got, ok := renderMetric("scope", metricdata.Metrics{
				Name: "state", Unit: "1", Description: "状態",
				Data: metricdata.Gauge[int64]{DataPoints: []metricdata.DataPoint[int64]{
					{Attributes: attribute.NewSet(attribute.String("k", "b")), Value: 1},
					{Attributes: attribute.NewSet(attribute.String("k", "a")), Value: 2},
				}},
			}, false)

			require.True(t, ok)
			assert.Equal(t, "scope state Gauge[int64] unit=\"1\" desc=\"状態\"\n"+
				"  {k=STRING:\"a\"} value=2\n  {k=STRING:\"b\"} value=1\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応しない種類は描画せずfalseを返す", func(t *testing.T) {
			t.Parallel()

			got, ok := renderMetric("scope", metricdata.Metrics{Data: metricdata.Gauge[float64]{}}, false)

			assert.False(t, ok)
			assert.Empty(t, got)
		})
	})
}

func Test_renderValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルと値を1行に描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  {k=STRING:\"v\"} value=-3\n"}, renderValues([]metricdata.DataPoint[int64]{
				{Attributes: attribute.NewSet(attribute.String("k", "v")), Value: -3},
			}))
		})
	})
}

func Test_renderHistogram(t *testing.T) {
	t.Parallel()

	point := metricdata.HistogramDataPoint[int64]{
		Count: 2, Bounds: []float64{5}, BucketCounts: []uint64{1, 1}, Sum: 10,
		Min: metricdata.NewExtrema[int64](3), Max: metricdata.NewExtrema[int64](7),
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("合計と最小と最大とbucketごとの件数を描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  {} count=2 bounds=[5] sum=10 min=3 max=7 buckets=[1 1]\n"},
				renderHistogram([]metricdata.HistogramDataPoint[int64]{point}, false))
		})

		t.Run("実測値なら件数と境界だけを描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  {} count=2 bounds=[5] <measured>\n"},
				renderHistogram([]metricdata.HistogramDataPoint[int64]{point}, true))
		})
	})
}

func Test_renderAttributes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した順のまま重複も残して型付きで描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `b=INT64:"1" a=STRING:"1" b=INT64:"2"`, renderAttributes([]attribute.KeyValue{
				attribute.Int("b", 1), attribute.String("a", "1"), attribute.Int("b", 2),
			}))
		})
	})
}
