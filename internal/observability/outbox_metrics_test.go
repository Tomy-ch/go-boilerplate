package observability_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/embedded"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"go-boilerplate/internal/observability"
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
			om, err := observability.NewOutboxMetrics(rec.MeterProvider())
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "broker", 42)
			om.IncDead(ctx, "broker")
			om.SetBlockedStreams(ctx, "broker", 3)

			assert.Equal(t, testkit.ExpandModule(outboxMetricsGolden), rec.Render(t))
		})

		t.Run("outbox 固有の全 metric が登録され記録できる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "http", 42)
			om.IncDead(ctx, "http")
			om.SetBlockedStreams(ctx, "http", 1)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			names := map[string]bool{}
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					names[m.Name] = true
				}
			}

			for _, want := range []string{"outbox.lag_seconds", "outbox.dead", "outbox.blocked_streams"} {
				assert.Contains(t, names, want)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			om, err := observability.NewOutboxMetrics(failingGaugeMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, om)
		})
	})
}

// metricByName は、ResourceMetrics から指定名の metric を 1 件取り出します。
func metricByName(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Metrics {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	t.Fatalf("metric %s not found", name)
	return metricdata.Metrics{}
}

func TestOutboxMetrics_IncDead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.dead を Sum[int64] として 1 加算する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.IncDead(ctx, "http")

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			// Sum[int64] への型アサートで、型誤実装（Gauge 化等）を検出可能にする。
			s, ok := metricByName(t, rm, "outbox.dead").Data.(metricdata.Sum[int64])
			require.True(t, ok)
			require.NotEmpty(t, s.DataPoints)
			assert.Equal(t, int64(1), s.DataPoints[0].Value)
			assert.Equal(t, "http", attributeOf(t, rm, "outbox.dead", "channel"))
			assert.False(t, metricPresent(rm, "outbox.lag_seconds"))
		})

		t.Run("複数回の計上は累積する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.IncDead(ctx, "http")
			om.IncDead(ctx, "http")
			om.IncDead(ctx, "http")

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			assert.Equal(t, int64(3), counterValueOf(t, rm, "outbox.dead"))
		})
	})
}

func TestOutboxMetrics_SetLagSeconds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.lag_seconds を Gauge[int64] として値を記録する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "http", 42)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			// Gauge[int64] への型アサートで、型誤実装（Sum 化等）を検出可能にする。
			g, ok := metricByName(t, rm, "outbox.lag_seconds").Data.(metricdata.Gauge[int64])
			require.True(t, ok)
			require.NotEmpty(t, g.DataPoints)
			assert.Equal(t, int64(42), g.DataPoints[0].Value)
			assert.Equal(t, "http", attrOfAny(t, rm, "outbox.lag_seconds", "channel"))
			assert.False(t, metricPresent(rm, "outbox.dead"))
		})

		t.Run("後の記録で上書きされ累積しない", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "http", 42)
			// pending 無しは 0 を記録する運用のため、直近値へ落ちることを固定する。
			om.SetLagSeconds(ctx, "http", 0)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			g, ok := metricByName(t, rm, "outbox.lag_seconds").Data.(metricdata.Gauge[int64])
			require.True(t, ok)
			require.NotEmpty(t, g.DataPoints)
			assert.Equal(t, int64(0), g.DataPoints[0].Value)
		})
	})
}

func TestOutboxMetrics_SetBlockedStreams(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox.blocked_streams を Gauge[int64] として値を記録する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetBlockedStreams(ctx, "realtime", 2)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			// Gauge[int64] への型アサートで、型誤実装（Sum 化等）を検出可能にする。
			g, ok := metricByName(t, rm, "outbox.blocked_streams").Data.(metricdata.Gauge[int64])
			require.True(t, ok)
			require.NotEmpty(t, g.DataPoints)
			assert.Equal(t, int64(2), g.DataPoints[0].Value)
			assert.Equal(t, "realtime", attrOfAny(t, rm, "outbox.blocked_streams", "channel"))
		})

		t.Run("後の記録で上書きされ累積しない", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetBlockedStreams(ctx, "realtime", 2)
			om.SetBlockedStreams(ctx, "realtime", 0)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			g, ok := metricByName(t, rm, "outbox.blocked_streams").Data.(metricdata.Gauge[int64])
			require.True(t, ok)
			require.NotEmpty(t, g.DataPoints)
			assert.Equal(t, int64(0), g.DataPoints[0].Value)
		})
	})
}

// lagSecondsOfChannel は、channel 属性で該当するデータ点の値を返します。
// 単一系列前提の DataPoints[0] 読みでは、複数チャネルが同時に記録されたときに
// 系列が混ざる退行（属性を落として 1 系列へ潰す等）を検出できません。
func lagSecondsOfChannel(t *testing.T, rm metricdata.ResourceMetrics, channel string) int64 {
	t.Helper()

	g, ok := metricByName(t, rm, "outbox.lag_seconds").Data.(metricdata.Gauge[int64])
	require.True(t, ok)
	for _, dp := range g.DataPoints {
		v, found := dp.Attributes.Value(attribute.Key("channel"))
		if found && v.AsString() == channel {
			return dp.Value
		}
	}
	t.Fatalf("channel %s のデータ点が見つかりません", channel)
	return 0
}

func TestOutboxMetrics_SetLagSeconds_channelSeries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("チャネルごとに独立した系列として記録する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

			om, err := observability.NewOutboxMetrics(provider)
			require.NoError(t, err)

			om.SetLagSeconds(ctx, "http", 42)
			om.SetLagSeconds(ctx, "realtime", 7)

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(ctx, &rm))

			assert.Equal(t, int64(42), lagSecondsOfChannel(t, rm, "http"))
			assert.Equal(t, int64(7), lagSecondsOfChannel(t, rm, "realtime"))
		})
	})
}
