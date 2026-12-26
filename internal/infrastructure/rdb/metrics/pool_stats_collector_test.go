package metrics

import (
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)
	collector := New(db)
	require.NotNil(t, collector)
}

func TestPoolStatsCollector_Describe(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)
	collector := New(db)

	ch := make(chan *prometheus.Desc, 20)
	collector.Describe(ch)
	close(ch)

	var descs []*prometheus.Desc
	for d := range ch {
		descs = append(descs, d)
	}

	// Gaugeのメトリクスが5つ、Counterのメトリクスが8つ、合計13個のDescが生成されることを確認します。
	assert.Len(t, descs, 13)
}

func TestPoolStatsCollector_Collect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義済みメトリクスを全て出力する", func(t *testing.T) {
			t.Parallel()

			db := testkit.NewTestDB(t)
			collector := New(db)

			ch := make(chan prometheus.Metric, 20)
			collector.Collect(ch)
			close(ch)

			var metrics []prometheus.Metric
			for m := range ch {
				metrics = append(metrics, m)
			}

			assert.Len(t, metrics, len(collector.metrics))
		})

		t.Run("名前と型と説明が期待値と一致する", func(t *testing.T) {
			t.Parallel()

			reg := prometheus.NewRegistry()
			require.NoError(t, reg.Register(New(testkit.NewTestDB(t))))

			families, err := reg.Gather()
			require.NoError(t, err)

			got := make([]string, 0, len(families))
			for _, mf := range families {
				got = append(got, mf.GetName()+" "+mf.GetType().String()+" "+mf.GetHelp())
			}
			assert.Equal(t, []string{
				"pgxpool_acquire_count_total COUNTER Total number of successful connection acquires from the pool.",
				"pgxpool_acquire_duration_seconds_total COUNTER Total duration of all successful connection acquires.",
				"pgxpool_acquired_conns GAUGE Number of currently acquired connections in the pool.",
				"pgxpool_canceled_acquire_count_total COUNTER Total number of canceled connection acquires.",
				"pgxpool_constructing_conns GAUGE Number of connections currently being constructed.",
				"pgxpool_empty_acquire_count_total COUNTER Total number of acquires that had to create a new connection because the pool was empty.",
				"pgxpool_empty_acquire_wait_time_seconds_total COUNTER Total duration of all acquires that had to wait for a connection because the pool was empty.",
				"pgxpool_idle_conns GAUGE Number of currently idle connections in the pool.",
				"pgxpool_max_conns GAUGE Maximum number of connections allowed in the pool.",
				"pgxpool_max_idle_destroy_count_total COUNTER Total number of connections destroyed due to max idle time.",
				"pgxpool_max_lifetime_destroy_count_total COUNTER Total number of connections destroyed due to max lifetime.",
				"pgxpool_new_conns_count_total COUNTER Total number of new connections created.",
				"pgxpool_total_conns GAUGE Total number of connections currently in the pool.",
			}, got)
		})

		t.Run("max_connsをゲージ値・型付きで出力する", func(t *testing.T) {
			t.Parallel()

			db := testkit.NewTestDB(t)
			collector := New(db)

			reg := prometheus.NewRegistry()
			require.NoError(t, reg.Register(collector))

			families, err := reg.Gather()
			require.NoError(t, err)

			var maxConns *dto.MetricFamily
			for _, mf := range families {
				if mf.GetName() == "pgxpool_max_conns" {
					maxConns = mf
					break
				}
			}
			require.NotNil(t, maxConns)

			assert.Equal(t, dto.MetricType_GAUGE, maxConns.GetType())
			require.Len(t, maxConns.GetMetric(), 1)
			expected := float64(db.Stats().MaxConns())
			assert.InDelta(t, expected, maxConns.GetMetric()[0].GetGauge().GetValue(), 0)
		})
	})
}

func TestNewRegisterer(t *testing.T) {
	t.Parallel()

	assert.Equal(t, prometheus.DefaultRegisterer, NewRegisterer())
}

func TestRegisterPoolStatsCollector(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初回登録", func(t *testing.T) {
			t.Parallel()

			reg := prometheus.NewRegistry()
			db := testkit.NewTestDB(t)
			collector := New(db)

			err := RegisterPoolStatsCollector(reg, collector)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("重複登録の場合はエラーを返さず無視する", func(t *testing.T) {
			t.Parallel()

			reg := prometheus.NewRegistry()
			db := testkit.NewTestDB(t)
			collector := New(db)

			err := RegisterPoolStatsCollector(reg, collector)
			require.NoError(t, err)

			err = RegisterPoolStatsCollector(reg, collector)
			require.NoError(t, err)
		})

		t.Run("AlreadyRegistered以外の登録エラーはそのまま返す", func(t *testing.T) {
			t.Parallel()

			reg := prometheus.NewRegistry()
			db := testkit.NewTestDB(t)
			collector := New(db)

			// collector が公開する pgxpool_max_conns と同名・別 help のメトリクスを先に登録しておくと、
			// 記述子の不整合により AlreadyRegisteredError ではない一般の登録エラーとなる。
			conflicting := prometheus.NewCounter(prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "max_conns",
				Help:      "conflicting metric with a different help string",
			})
			require.NoError(t, reg.Register(conflicting))

			err := RegisterPoolStatsCollector(reg, collector)
			require.Error(t, err)

			var alreadyRegisteredErr prometheus.AlreadyRegisteredError
			assert.False(t, xerrors.As(err, &alreadyRegisteredErr))
		})
	})
}
