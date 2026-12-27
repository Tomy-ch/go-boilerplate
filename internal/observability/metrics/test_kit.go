package metrics

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// ObservedWorkerMetrics は、計上内容を読み出せる WorkerMetrics です。
type ObservedWorkerMetrics struct {
	*WorkerMetrics

	reader *sdkmetric.ManualReader
}

// ObservedHTTPClientMetrics は、計上内容を読み出せる HTTPClientMetrics です。
type ObservedHTTPClientMetrics struct {
	*HTTPClientMetrics

	reader *sdkmetric.ManualReader
}

// ObservedRealtimeMetrics は、計上内容（label と値）を読み出せる RealtimeMetrics です。
type ObservedRealtimeMetrics struct {
	*RealtimeMetrics

	reader *sdkmetric.ManualReader
}

// NewNoopWorkerMetrics は、テスト用に no-op の MeterProvider から WorkerMetrics を生成します。
func NewNoopWorkerMetrics(t *testing.T) *WorkerMetrics {
	t.Helper()
	wm, err := NewWorkerMetrics(metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatalf("failed to build noop worker metrics: %v", err)
	}
	return wm
}

// NewObservedWorkerMetrics は、呼び出し元が計上結果を検証できる WorkerMetrics を返します。
func NewObservedWorkerMetrics(t *testing.T) *ObservedWorkerMetrics {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	metrics, err := NewWorkerMetrics(provider)
	require.NoError(t, err)

	return &ObservedWorkerMetrics{WorkerMetrics: metrics, reader: reader}
}

// CounterValue は、ラベルを持たない worker のカウンター値を返します。未記録の場合は -1 を返します。
func (o *ObservedWorkerMetrics) CounterValue(t *testing.T, name string) int64 {
	t.Helper()

	var collected metricdata.ResourceMetrics
	require.NoError(t, o.reader.Collect(context.Background(), &collected))
	metric, found := findMetric(collected, name)
	if !found {
		return -1
	}

	sum, ok := metric.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	require.Len(t, sum.DataPoints, 1)

	return sum.DataPoints[0].Value
}

// NewNoopHTTPClientMetrics は、テスト用に no-op の MeterProvider から HTTPClientMetrics を生成します。
func NewNoopHTTPClientMetrics(t *testing.T) *HTTPClientMetrics {
	t.Helper()
	hm, err := NewHTTPClientMetrics(metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatalf("failed to build noop http client metrics: %v", err)
	}
	return hm
}

// NewObservedRealtimeMetrics は、計上内容を読み出せる RealtimeMetrics を返します。
// 計上先の label と値を検証したい呼び出し元テストで使用します。
func NewObservedRealtimeMetrics(t *testing.T) *ObservedRealtimeMetrics {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	rm, err := NewRealtimeMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("failed to build observed realtime metrics: %v", err)
	}

	return &ObservedRealtimeMetrics{RealtimeMetrics: rm, reader: reader}
}

// CounterValue は、metricName の counter のうち labelKey=labelValue の点の値を返します。
// 該当する点が無ければ -1 を返します（0 は「0 が計上された」であり、両者は区別すべき別の事実です）。
func (o *ObservedRealtimeMetrics) CounterValue(t *testing.T, metricName, labelKey, labelValue string) int64 {
	t.Helper()

	var rm metricdata.ResourceMetrics
	if err := o.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect realtime metrics: %v", err)
	}

	m, found := findMetric(rm, metricName)
	if !found {
		return -1
	}

	sum, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("metric %s is not an int64 counter", metricName)
	}

	for _, dp := range sum.DataPoints {
		if matchesLabel(dp.Attributes, labelKey, labelValue) {
			return dp.Value
		}
	}

	return -1
}

// findMetric は、収集結果から名前が一致する metric を 1 件返します。
func findMetric(rm metricdata.ResourceMetrics, metricName string) (metricdata.Metrics, bool) {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == metricName {
				return m, true
			}
		}
	}

	return metricdata.Metrics{}, false
}

// matchesLabel は、データポイントが labelKey=labelValue を持つかを返します。
func matchesLabel(attrs attribute.Set, labelKey, labelValue string) bool {
	v, found := attrs.Value(attribute.Key(labelKey))

	return found && v.AsString() == labelValue
}

// HistogramCount は、metricName の histogram に記録した回数を、全系列の合計で返します（未記録なら 0）。
func (o *ObservedRealtimeMetrics) HistogramCount(t *testing.T, metricName string) uint64 {
	t.Helper()

	var rm metricdata.ResourceMetrics
	if err := o.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect realtime metrics: %v", err)
	}

	m, found := findMetric(rm, metricName)
	if !found {
		return 0
	}

	switch h := m.Data.(type) {
	case metricdata.Histogram[float64]:
		return totalHistogramCount(h.DataPoints)
	case metricdata.Histogram[int64]:
		return totalHistogramCount(h.DataPoints)
	default:
		t.Fatalf("metric %s is not a histogram", metricName)

		return 0
	}
}

// totalHistogramCount は、全データポイントの記録回数を合計します。
func totalHistogramCount[N int64 | float64](points []metricdata.HistogramDataPoint[N]) uint64 {
	var total uint64
	for _, dp := range points {
		total += dp.Count
	}

	return total
}

// NewObservedHTTPClientMetrics は、計上内容を読み出せる HTTPClientMetrics を返します。
// 計上先の label を検証したい呼び出し元テストで使用します。
func NewObservedHTTPClientMetrics(t *testing.T) *ObservedHTTPClientMetrics {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	hm, err := NewHTTPClientMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("failed to build observed http client metrics: %v", err)
	}

	return &ObservedHTTPClientMetrics{HTTPClientMetrics: hm, reader: reader}
}

// LabelValues は、metricName の counter に付いた labelKey の値を返します（未計上なら空）。
// 返るのは counter のデータポイント単位、すなわち計上された label 組であり、記録回数ではありません
// （同一 label 組へ何回記録しても cumulative counter の 1 データポイントに集約されます）。
// metricName が int64 counter でない場合は、テストキットの誤用としてテストを失敗させます。
func (o *ObservedHTTPClientMetrics) LabelValues(t *testing.T, metricName, labelKey string) []string {
	t.Helper()

	var rm metricdata.ResourceMetrics
	if err := o.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect http client metrics: %v", err)
	}

	values, ok := counterLabelValues(rm, metricName, labelKey)
	if !ok {
		t.Fatalf("metric %s is not an int64 counter", metricName)
	}
	return values
}

// counterLabelValues は、rm から metricName の int64 counter を探し、各データポイントの labelKey の値を返します。
// metricName の指標が int64 counter でない場合は ok=false を返します（未計上の場合は空・ok=true）。
func counterLabelValues(rm metricdata.ResourceMetrics, metricName, labelKey string) ([]string, bool) {
	var values []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				return nil, false
			}
			for _, dp := range sum.DataPoints {
				if v, found := dp.Attributes.Value(attribute.Key(labelKey)); found {
					values = append(values, v.String())
				}
			}
		}
	}
	return values, true
}

// NewNoopOutboxMetrics は、テスト用に no-op の MeterProvider から OutboxMetrics を生成します。
func NewNoopOutboxMetrics(t *testing.T) *OutboxMetrics {
	t.Helper()
	om, err := NewOutboxMetrics(metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatalf("failed to build noop outbox metrics: %v", err)
	}
	return om
}

// NewNoopRealtimeMetrics は、テスト用に no-op の MeterProvider から RealtimeMetrics を生成します。
func NewNoopRealtimeMetrics(t *testing.T) *RealtimeMetrics {
	t.Helper()
	rm, err := NewRealtimeMetrics(metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatalf("failed to build noop realtime metrics: %v", err)
	}
	return rm
}
