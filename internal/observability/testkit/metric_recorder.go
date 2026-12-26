// Package testkit は、計装の出力を前後で比べるための記録と描画を提供します。
// 描画は順序・型・値を落とさない決まった形の文字列で、期待値のファイルとそのまま比べられます。
package testkit

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// measuredMark は、実測値の代わりに描画する文字列です。
const measuredMark = "<measured>"

// MetricRecorder は、計上された OTel メトリクスを読み出せる記録器です。
type MetricRecorder struct {
	provider *sdkmetric.MeterProvider
	reader   *sdkmetric.ManualReader
}

// NewMetricRecorder は、テスト終了時に停止する MetricRecorder を返します。
func NewMetricRecorder(t *testing.T) *MetricRecorder {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })

	return &MetricRecorder{provider: provider, reader: reader}
}

// MeterProvider は、計装へ注入する MeterProvider を返します。
func (r *MetricRecorder) MeterProvider() *sdkmetric.MeterProvider { return r.provider }

// Render は、計上済みの全メトリクスを、スコープ・名前・ラベルの順に並べて描画します。
// measured に名前を挙げた histogram は、実測値（合計・最小・最大・bucket ごとの件数）を伏せます。
func (r *MetricRecorder) Render(t *testing.T, measured ...string) string {
	t.Helper()

	var rm metricdata.ResourceMetrics
	require.NoError(t, r.reader.Collect(context.Background(), &rm))

	var blocks []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			block, ok := renderMetric(sm.Scope.Name, m, slices.Contains(measured, m.Name))
			require.Truef(t, ok, "描画に対応していない種類のメトリクス: %s (%T)", m.Name, m.Data)
			blocks = append(blocks, block)
		}
	}
	slices.Sort(blocks)

	return strings.Join(blocks, "")
}

// renderMetric は、1 メトリクスの定義と全データポイントを描画します。対応しない種類なら ok=false を返します。
func renderMetric(scope string, m metricdata.Metrics, measured bool) (string, bool) {
	var (
		kind   string
		points []string
	)

	switch d := m.Data.(type) {
	case metricdata.Sum[int64]:
		kind = fmt.Sprintf("Sum[int64] monotonic=%t %s", d.IsMonotonic, d.Temporality)
		points = renderValues(d.DataPoints)
	case metricdata.Gauge[int64]:
		kind = "Gauge[int64]"
		points = renderValues(d.DataPoints)
	case metricdata.Histogram[int64]:
		kind = fmt.Sprintf("Histogram[int64] %s", d.Temporality)
		points = renderHistogram(d.DataPoints, measured)
	case metricdata.Histogram[float64]:
		kind = fmt.Sprintf("Histogram[float64] %s", d.Temporality)
		points = renderHistogram(d.DataPoints, measured)
	default:
		return "", false
	}
	slices.Sort(points)

	return fmt.Sprintf("%s %s %s unit=%q desc=%q\n%s",
		scope, m.Name, kind, m.Unit, m.Description, strings.Join(points, "")), true
}

func renderValues(points []metricdata.DataPoint[int64]) []string {
	lines := make([]string, 0, len(points))
	for _, p := range points {
		lines = append(lines, fmt.Sprintf("  {%s} value=%d\n", renderAttributes(p.Attributes.ToSlice()), p.Value))
	}

	return lines
}

func renderHistogram[N int64 | float64](points []metricdata.HistogramDataPoint[N], measured bool) []string {
	lines := make([]string, 0, len(points))
	for _, p := range points {
		values := measuredMark
		if !measured {
			minimum, _ := p.Min.Value()
			maximum, _ := p.Max.Value()
			values = fmt.Sprintf("sum=%v min=%v max=%v buckets=%v", p.Sum, minimum, maximum, p.BucketCounts)
		}
		lines = append(lines, fmt.Sprintf("  {%s} count=%d bounds=%v %s\n",
			renderAttributes(p.Attributes.ToSlice()), p.Count, p.Bounds, values))
	}

	return lines
}

// renderAttributes は、属性を与えられた順に、型の付いた形で描画します。
func renderAttributes(attrs []attribute.KeyValue) string {
	parts := make([]string, 0, len(attrs))
	for _, a := range attrs {
		parts = append(parts, fmt.Sprintf("%s=%s:%q", a.Key, a.Value.Type(), a.Value.String()))
	}

	return strings.Join(parts, " ")
}
