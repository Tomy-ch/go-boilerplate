package metrics

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewNoopWorkerMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("no-op MeterProvider から WorkerMetrics を生成する", func(t *testing.T) {
			t.Parallel()

			wm := NewNoopWorkerMetrics(t)
			require.NotNil(t, wm)
			assert.NotPanics(t, func() { wm.Processed(context.Background()) })
		})
	})
}

func TestNewObservedWorkerMetrics(t *testing.T) {
	t.Parallel()

	metrics := NewObservedWorkerMetrics(t)
	require.NotNil(t, metrics.WorkerMetrics)
	metrics.Failed(t.Context())
	var collected metricdata.ResourceMetrics
	require.NoError(t, metrics.reader.Collect(t.Context(), &collected))
	_, found := findMetric(collected, "worker.failed")
	assert.True(t, found)
}

func TestObservedWorkerMetrics_CounterValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定したカウンターの合計を返す", func(t *testing.T) {
			t.Parallel()

			metrics := NewObservedWorkerMetrics(t)
			metrics.Failed(t.Context())
			metrics.DLQ(t.Context())
			metrics.DLQ(t.Context())
			assert.Equal(t, int64(2), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("指定したカウンターが未記録なら -1 を返す", func(t *testing.T) {
			t.Parallel()

			metrics := NewObservedWorkerMetrics(t)
			metrics.Failed(t.Context())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})
	})
}

func TestNewNoopHTTPClientMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("no-op MeterProvider から HTTPClientMetrics を生成する", func(t *testing.T) {
			t.Parallel()

			hm := NewNoopHTTPClientMetrics(t)
			require.NotNil(t, hm)
			assert.NotPanics(t, func() { hm.RecordRetry(context.Background(), "sample") })
		})
	})
}

func TestNewNoopOutboxMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("no-op MeterProvider から OutboxMetrics を生成する", func(t *testing.T) {
			t.Parallel()

			om := NewNoopOutboxMetrics(t)
			assert.NotPanics(t, func() { om.IncDead(context.Background(), "http") })
		})
	})
}

func TestNewObservedHTTPClientMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計上を読み出せる HTTPClientMetrics を返す", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			require.NotNil(t, obs.HTTPClientMetrics)

			obs.RecordError(context.Background(), "acct", "transport")

			assert.Equal(t, []string{"transport"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})
	})
}

func TestObservedHTTPClientMetrics_LabelValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計上された label 組を全件返す", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			ctx := context.Background()
			obs.RecordError(ctx, "acct", "transport")
			obs.RecordError(ctx, "acct", "canceled")

			assert.ElementsMatch(t, []string{"transport", "canceled"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})

		t.Run("同一 label 組への複数回の記録は 1 件へ集約される", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			ctx := context.Background()
			obs.RecordError(ctx, "acct", "transport")
			obs.RecordError(ctx, "acct", "transport")

			assert.Equal(t, []string{"transport"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})

		t.Run("未計上の指標に対しては空を返す", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)

			assert.Empty(t, obs.LabelValues(t, "httpclient.errors", "reason"))
		})
	})
}

func Test_counterLabelValues(t *testing.T) {
	t.Parallel()

	// collect は、obs への計上結果を ResourceMetrics として取り出す。
	collect := func(t *testing.T, obs *ObservedHTTPClientMetrics) metricdata.ResourceMetrics {
		t.Helper()
		var rm metricdata.ResourceMetrics
		require.NoError(t, obs.reader.Collect(context.Background(), &rm))
		return rm
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した counter のデータポイントから label 値を全件返す", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			ctx := context.Background()
			obs.RecordError(ctx, "acct", "transport")
			obs.RecordError(ctx, "acct", "canceled")

			got, ok := counterLabelValues(collect(t, obs), "httpclient.errors", "reason")

			require.True(t, ok)
			assert.ElementsMatch(t, []string{"transport", "canceled"}, got)
		})

		t.Run("指標に存在しない label キーは値を返さない", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			obs.RecordError(context.Background(), "acct", "transport")

			got, ok := counterLabelValues(collect(t, obs), "httpclient.errors", "unknown_label")

			require.True(t, ok)
			assert.Empty(t, got)
		})

		t.Run("名前が一致しない指標は無視する", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			obs.RecordError(context.Background(), "acct", "transport")

			got, ok := counterLabelValues(collect(t, obs), "httpclient.requests", "status_class")

			require.True(t, ok)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("int64 counter でない指標を指定した場合は ok=false を返す", func(t *testing.T) {
			t.Parallel()

			obs := NewObservedHTTPClientMetrics(t)
			// latency は Histogram のため counter として読み出せない（テストキットの誤用にあたる）。
			obs.RecordLatencyMs(context.Background(), "acct", 12)

			got, ok := counterLabelValues(collect(t, obs), "httpclient.request_latency_ms", "downstream")

			assert.False(t, ok)
			assert.Nil(t, got)
		})
	})
}

func TestNewNoopRealtimeMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("no-op MeterProvider から RealtimeMetrics を生成する", func(t *testing.T) {
			t.Parallel()

			rm := NewNoopRealtimeMetrics(t)
			assert.NotPanics(t, func() { rm.ConnectionRegistered(context.Background()) })
		})
	})
}

func TestNewObservedRealtimeMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計上した値を読み戻せる RealtimeMetrics を返す", func(t *testing.T) {
			t.Parallel()

			o := NewObservedRealtimeMetrics(t)

			o.ConnectionRejected(context.Background(), "capacity")

			assert.Equal(t, int64(1), o.CounterValue(t, "realtime.connections.rejected", "reason", "capacity"))
		})
	})
}

func TestObservedRealtimeMetrics_CounterValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("label が一致する点の値を返す", func(t *testing.T) {
			t.Parallel()

			o := NewObservedRealtimeMetrics(t)
			o.CleanupInstances(context.Background(), "detected", 3)
			o.CleanupInstances(context.Background(), "deleted", 5)

			assert.Equal(t, int64(3), o.CounterValue(t, "realtime.cleanup.instances", "outcome", "detected"))
			assert.Equal(t, int64(5), o.CounterValue(t, "realtime.cleanup.instances", "outcome", "deleted"))
		})

		t.Run("label が一致する点が無ければ -1 を返す", func(t *testing.T) {
			t.Parallel()

			o := NewObservedRealtimeMetrics(t)
			o.CleanupInstances(context.Background(), "detected", 3)

			assert.Equal(t, int64(-1), o.CounterValue(t, "realtime.cleanup.instances", "outcome", "failed"))
		})

		t.Run("未記録なら -1 を返す", func(t *testing.T) {
			t.Parallel()

			// 0 は「0 が計上された」なので、未計上と同じ値にしてはいけません。
			o := NewObservedRealtimeMetrics(t)

			assert.Equal(t, int64(-1), o.CounterValue(t, "realtime.cleanup.instances", "outcome", "failed"))
		})
	})
}

func TestObservedRealtimeMetrics_HistogramCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整数の histogram は全系列の回数を合計する", func(t *testing.T) {
			t.Parallel()

			o := NewObservedRealtimeMetrics(t)
			o.ReplayExecuted(context.Background(), "initial", 10)
			o.ReplayExecuted(context.Background(), "initial", 20)
			o.ReplayExecuted(context.Background(), "recovery", 30)

			assert.Equal(t, uint64(3), o.HistogramCount(t, "realtime.replay.depth"))
		})

		t.Run("記録した点の数を返す", func(t *testing.T) {
			t.Parallel()

			o := NewObservedRealtimeMetrics(t)
			o.DeliveryLatency(context.Background(), 12)
			o.DeliveryLatency(context.Background(), 34)

			assert.Equal(t, uint64(2), o.HistogramCount(t, "realtime.delivery.latency_ms"))
		})

		t.Run("未記録なら 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, uint64(0), NewObservedRealtimeMetrics(t).HistogramCount(t, "realtime.catchup.lag_ms"))
		})
	})
}

func Test_totalHistogramCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全データポイントの記録回数を合計する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, uint64(5), totalHistogramCount([]metricdata.HistogramDataPoint[int64]{
				{Count: 2}, {Count: 3},
			}))
		})

		t.Run("データポイントが無ければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, uint64(0), totalHistogramCount([]metricdata.HistogramDataPoint[float64]{}))
		})
	})
}

func Test_findMetric(t *testing.T) {
	t.Parallel()

	rm := metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{
		{Metrics: []metricdata.Metrics{{Name: "a"}, {Name: "b"}}},
	}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が一致する metric を返す", func(t *testing.T) {
			t.Parallel()

			got, found := findMetric(rm, "b")

			require.True(t, found)
			assert.Equal(t, "b", got.Name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一致が無ければ見つからないことを返す", func(t *testing.T) {
			t.Parallel()

			_, found := findMetric(rm, "missing")

			assert.False(t, found)
		})
	})
}

func Test_matchesLabel(t *testing.T) {
	t.Parallel()

	attrs := attribute.NewSet(attribute.String("reason", "capacity"))

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーと値が一致すれば真", func(t *testing.T) {
			t.Parallel()

			assert.True(t, matchesLabel(attrs, "reason", "capacity"))
		})

		t.Run("キーが無い・値が違えば偽", func(t *testing.T) {
			t.Parallel()

			assert.False(t, matchesLabel(attrs, "trigger", "capacity"))
			assert.False(t, matchesLabel(attrs, "reason", "degraded"))
		})
	})
}
