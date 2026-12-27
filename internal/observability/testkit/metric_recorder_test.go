package testkit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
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

// TestMetricRecorder_InstallGlobal は、OTel の global を差し替えるため直列に実行します。
func TestMetricRecorder_InstallGlobal(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("終了までglobalへの計上を受け取り、終了後に元へ戻す", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			PreserveGlobalProviders(t)
			before := otel.GetMeterProvider()

			installed := t.Run("差し替え", func(t *testing.T) {
				t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
				rec := NewMetricRecorder(t)
				rec.InstallGlobal(t)
				c, err := otel.GetMeterProvider().Meter("scope").Int64Counter("count")
				require.NoError(t, err)
				c.Add(context.Background(), 2)

				assert.Contains(t, rec.Render(t), "  {} value=2\n")
			})

			require.True(t, installed)
			assert.Equal(t, before, otel.GetMeterProvider())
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

			first, second := renderLatency(t, base), renderLatency(t, base)
			assert.Equal(t, first, second)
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

func TestMetricRecorder_HistogramSum(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルの異なるデータポイントを合わせた合計を返す", func(t *testing.T) {
			t.Parallel()

			rec := NewMetricRecorder(t)
			h, err := rec.MeterProvider().Meter("scope").Float64Histogram("latency")
			require.NoError(t, err)
			h.Record(context.Background(), 1.5, metric.WithAttributes(attribute.String("k", "a")))
			h.Record(context.Background(), 2.25, metric.WithAttributes(attribute.String("k", "b")))

			assert.InDelta(t, 3.75, rec.HistogramSum(t, "latency"), 0)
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
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負の実測値は伏せずに不正として示す", func(t *testing.T) {
			t.Parallel()

			negative := point
			negative.Min = metricdata.NewExtrema[int64](-1)
			assert.Equal(t, []string{"  {} count=2 bounds=[5] <invalid>\n"},
				renderHistogram([]metricdata.HistogramDataPoint[int64]{negative}, true))
		})

		t.Run("最小値の無い実測値は不正として示す", func(t *testing.T) {
			t.Parallel()

			missing := point
			missing.Min = metricdata.Extrema[int64]{}
			assert.Equal(t, []string{"  {} count=2 bounds=[5] <invalid>\n"},
				renderHistogram([]metricdata.HistogramDataPoint[int64]{missing}, true))
		})
	})
}

func Test_renderExtrema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0と未設定を区別して描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "0", renderExtrema(metricdata.NewExtrema(0.0)))
			assert.Equal(t, "none", renderExtrema(metricdata.Extrema[float64]{}))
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

func Test_renderValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子の配列とmapの要素にも型を付ける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `SLICE:[INT64:"1" MAP:{k=FLOAT64:"1"}]`, renderValue(attribute.SliceValue(
				attribute.IntValue(1), attribute.MapValue(attribute.Float64("k", 1)),
			)))
		})

		t.Run("文字列と整数を区別する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `STRING:"1"`, renderValue(attribute.StringValue("1")))
			assert.Equal(t, `INT64:"1"`, renderValue(attribute.IntValue(1)))
		})
	})
}
