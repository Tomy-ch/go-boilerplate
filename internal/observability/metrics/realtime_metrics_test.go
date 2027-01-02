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

//go:embed testdata/realtime_metrics.golden
var realtimeMetricsGolden string

// failingUpDownMeterProvider は、Int64UpDownCounter 生成に失敗する Meter を返す MeterProvider スタブです。
// NewRealtimeMetrics は最初に Int64UpDownCounter(connections.active) を呼ぶため、生成失敗経路を通せます。
type failingUpDownMeterProvider struct{ embedded.MeterProvider }

// failingUpDownMeter は、Int64UpDownCounter 生成のみエラーを返す Meter スタブです。
type failingUpDownMeter struct{ metric.Meter }

func (failingUpDownMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter {
	return failingUpDownMeter{}
}

func (failingUpDownMeter) Int64UpDownCounter(
	string, ...metric.Int64UpDownCounterOption,
) (metric.Int64UpDownCounter, error) {
	return nil, errMeter
}

func newRecordedRealtimeMetrics(t *testing.T) (*metrics.RealtimeMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	rm, err := metrics.NewRealtimeMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return rm, rec
}

func TestNewRealtimeMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と計上した値が期待値のファイルと一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			rec := testkit.NewMetricRecorder(t)
			rm, err := metrics.NewRealtimeMetrics(rec.MeterProvider())
			require.NoError(t, err)

			rm.ConnectionRegistered(ctx)
			rm.ConnectionRegistered(ctx)
			rm.ConnectionEstablished(ctx, false)
			rm.ConnectionEstablished(ctx, true)
			rm.ConnectionRejected(ctx, "capacity")
			rm.ConnectionClosed(ctx, "client_gone", 1500.5)
			rm.ReplayExecuted(ctx, "initial", 4)
			rm.ReplayFailed(ctx)
			rm.ReplayStarted(ctx)
			rm.ReplayStarted(ctx)
			rm.ReplayFinished(ctx)
			rm.ReplayAdmissionTimedOut(ctx)
			rm.CatchUpLag(ctx, 30.5)
			rm.DeliveryLatency(ctx, 80.5)
			rm.EventLogAppended(ctx, "ok")
			rm.EventLogLag(ctx, 4.5)
			rm.WakeupPublishFailed(ctx)
			rm.RecoveryExecuted(ctx, "error")
			rm.RevocationChecked(ctx, "error")
			rm.LeaseHeartbeatFailed(ctx)
			rm.CleanupExecuted(ctx, "ok")
			rm.CleanupInstances(ctx, "reclaimed", 2)

			assert.Equal(t, testkit.ExpandModule(realtimeMetricsGolden), rec.Render(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			rm, err := metrics.NewRealtimeMetrics(failingUpDownMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, rm)
		})
	})
}

func TestRealtimeResultLabels(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("result の値として出る語は ok と error と conflict", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "ok", metrics.RealtimeResultOK)
			assert.Equal(t, "error", metrics.RealtimeResultError)
			assert.Equal(t, "conflict", metrics.RealtimeResultConflict)
		})
	})
}

func TestRealtimeMetrics_ConnectionRegistered(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引に居る接続数だけを 1 増やし、受け入れ数は動かさない", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			// 索引に載った直後に 503 で断つ経路があるため、この 2 つは別々に数える。
			rm.ConnectionRegistered(context.Background())

			assert.Equal(t, `realtime.connections.active
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ConnectionEstablished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定した接続数を計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ConnectionEstablished(context.Background(), false)

			assert.Equal(t, `realtime.connections.accepted
  {} value=1
`, metrics.RenderPoints(t, rec))
		})

		t.Run("cursor を伴う接続だけ張り直しとして数える", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ConnectionEstablished(context.Background(), true)
			rm.ConnectionEstablished(context.Background(), false)

			assert.Equal(t, `realtime.connections.accepted
  {} value=2
realtime.connections.reconnects
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ConnectionRejected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拒否を理由別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ConnectionRejected(context.Background(), "capacity")
			rm.ConnectionRejected(context.Background(), "capacity")
			rm.ConnectionRejected(context.Background(), "degraded")

			assert.Equal(t, `realtime.connections.rejected
  {reason=STRING:"capacity"} value=2
  {reason=STRING:"degraded"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ConnectionClosed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続を 1 本減らし理由別に計上して継続時間を記録する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ConnectionRegistered(context.Background())
			rm.ConnectionClosed(context.Background(), "slow_client", 250)

			assert.Equal(t, `realtime.connections.active
  {} value=0
realtime.connections.closed
  {reason=STRING:"slow_client"} value=1
realtime.connections.duration_ms
  {} count=1 sum=250 min=250 max=250
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ReplayExecuted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("契機別に実行回数と event 数を計上し追いついた件数の分布を残す", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ReplayExecuted(context.Background(), "catchup", 4)

			assert.Equal(t, `realtime.replay.depth
  {trigger=STRING:"catchup"} count=1 sum=4 min=4 max=4
realtime.replay.events
  {trigger=STRING:"catchup"} value=4
realtime.replay.executions
  {trigger=STRING:"catchup"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ReplayFailed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取り失敗を計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ReplayFailed(context.Background())

			assert.Equal(t, `realtime.replay.failures
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ReplayStarted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走っている本数を 1 増やす", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ReplayStarted(context.Background())

			assert.Equal(t, `realtime.replay.in_flight
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ReplayFinished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走っている本数を 1 減らす", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ReplayStarted(context.Background())
			rm.ReplayFinished(context.Background())

			assert.Equal(t, `realtime.replay.in_flight
  {} value=0
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_ReplayAdmissionTimedOut(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("枠を待ち切れなかった回数を計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.ReplayAdmissionTimedOut(context.Background())

			assert.Equal(t, `realtime.replay.admission_timeouts
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_CatchUpLag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("wakeup から読み終わりまでの時間を記録する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.CatchUpLag(context.Background(), 33.5)

			assert.Equal(t, `realtime.catchup.lag_ms
  {} count=1 sum=33.5 min=33.5 max=33.5
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_DeliveryLatency(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発生から SSE 書き込みまでの時間を記録する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.DeliveryLatency(context.Background(), 120)

			assert.Equal(t, `realtime.delivery.latency_ms
  {} count=1 sum=120 min=120 max=120
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_EventLogAppended(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追記を結果別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.EventLogAppended(context.Background(), "ok")
			rm.EventLogAppended(context.Background(), "conflict")

			assert.Equal(t, `realtime.eventlog.appends
  {result=STRING:"conflict"} value=1
  {result=STRING:"ok"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_EventLogLag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outbox 行の作成から追記までの時間を記録する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.EventLogLag(context.Background(), 80)

			assert.Equal(t, `realtime.eventlog.lag_ms
  {} count=1 sum=80 min=80 max=80
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_WakeupPublishFailed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("wakeup の publish 失敗を計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.WakeupPublishFailed(context.Background())

			assert.Equal(t, `realtime.wakeup.publish_failures
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_RecoveryExecuted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信先の作り直しを結果別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.RecoveryExecuted(context.Background(), "ok")
			rm.RecoveryExecuted(context.Background(), "ok")
			rm.RecoveryExecuted(context.Background(), "error")

			assert.Equal(t, `realtime.recovery.executions
  {result=STRING:"error"} value=1
  {result=STRING:"ok"} value=2
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_RevocationChecked(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効の照合を結果別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.RevocationChecked(context.Background(), "ok")
			rm.RevocationChecked(context.Background(), "error")
			rm.RevocationChecked(context.Background(), "error")

			assert.Equal(t, `realtime.revocation_check.executions
  {result=STRING:"error"} value=2
  {result=STRING:"ok"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_LeaseHeartbeatFailed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lease の heartbeat 失敗を計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.LeaseHeartbeatFailed(context.Background())

			assert.Equal(t, `realtime.lease.heartbeat_failures
  {} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_CleanupExecuted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブの実行を結果別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.CleanupExecuted(context.Background(), "ok")

			assert.Equal(t, `realtime.cleanup.executions
  {result=STRING:"ok"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestRealtimeMetrics_CleanupInstances(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("扱った instance 数を処理のされ方別に計上する", func(t *testing.T) {
			t.Parallel()

			rm, rec := newRecordedRealtimeMetrics(t)

			rm.CleanupInstances(context.Background(), "detected", 5)
			rm.CleanupInstances(context.Background(), "skipped", 2)

			assert.Equal(t, `realtime.cleanup.instances
  {outcome=STRING:"detected"} value=5
  {outcome=STRING:"skipped"} value=2
`, metrics.RenderPoints(t, rec))
		})
	})
}
