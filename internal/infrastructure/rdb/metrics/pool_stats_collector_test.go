package metrics

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// poolConnLifetime は、寿命切れを短い時間で起こすための接続の寿命です。
const poolConnLifetime = 200 * time.Millisecond

func TestNew(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)
	collector := New(db)
	require.NotNil(t, collector)
}

// unlabeledValues は、全系列がラベルの無い 1 点だけを持つことを確かめ、名前ごとの値を返します。
func unlabeledValues(t *testing.T, g prometheus.Gatherer) map[string]float64 {
	t.Helper()

	families, err := g.Gather()
	require.NoError(t, err)

	got := make(map[string]float64, len(families))
	for _, mf := range families {
		require.Len(t, mf.GetMetric(), 1)
		m := mf.GetMetric()[0]
		assert.Empty(t, m.GetLabel())
		got[mf.GetName()] = m.GetGauge().GetValue() + m.GetCounter().GetValue()
	}

	return got
}

// assertStatExported は、stat の各値が、対応する名前の系列としてラベル無しで出力されることを確かめます。
func assertStatExported(t *testing.T, stat *pgxpool.Stat) {
	t.Helper()

	fixed := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	fixed.EXPECT().Stats().Return(stat)
	reg := prometheus.NewRegistry()
	require.NoError(t, reg.Register(New(fixed)))
	assert.Equal(t, map[string]float64{
		"pgxpool_acquired_conns":                        float64(stat.AcquiredConns()),
		"pgxpool_idle_conns":                            float64(stat.IdleConns()),
		"pgxpool_total_conns":                           float64(stat.TotalConns()),
		"pgxpool_constructing_conns":                    float64(stat.ConstructingConns()),
		"pgxpool_max_conns":                             float64(stat.MaxConns()),
		"pgxpool_acquire_count_total":                   float64(stat.AcquireCount()),
		"pgxpool_acquire_duration_seconds_total":        stat.AcquireDuration().Seconds(),
		"pgxpool_canceled_acquire_count_total":          float64(stat.CanceledAcquireCount()),
		"pgxpool_empty_acquire_count_total":             float64(stat.EmptyAcquireCount()),
		"pgxpool_new_conns_count_total":                 float64(stat.NewConnsCount()),
		"pgxpool_max_lifetime_destroy_count_total":      float64(stat.MaxLifetimeDestroyCount()),
		"pgxpool_max_idle_destroy_count_total":          float64(stat.MaxIdleDestroyCount()),
		"pgxpool_empty_acquire_wait_time_seconds_total": stat.EmptyAcquireWaitTime().Seconds(),
	}, unlabeledValues(t, reg))
}

// newRecyclingPool は、寿命と待機の上限が短い専用の接続プールを返します。
// 接続を張る直前に beforeConnect を呼びます。
func newRecyclingPool(t *testing.T, beforeConnect func(context.Context) error) *pgxpool.Pool {
	t.Helper()

	cfg := config.MockConfigForTest(t)
	poolCfg, err := pgxpool.ParseConfig(
		driver.DSNWithTimeZoneString(config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg)),
	)
	require.NoError(t, err)
	poolCfg.MaxConns = 2
	poolCfg.MinConns = 0
	poolCfg.MaxConnLifetime = poolConnLifetime
	poolCfg.MaxConnIdleTime = time.Millisecond
	poolCfg.HealthCheckPeriod = 5 * time.Millisecond
	poolCfg.BeforeConnect = func(ctx context.Context, _ *pgx.ConnConfig) error { return beforeConnect(ctx) }

	pool, err := pgxpool.NewWithConfig(context.Background(), poolCfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return pool
}

// expireByLifetime は、接続を 2 本とも寿命より長く持ってから返し、寿命切れで破棄させます。
func expireByLifetime(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	first, err := pool.Acquire(context.Background())
	require.NoError(t, err)
	second, err := pool.Acquire(context.Background())
	require.NoError(t, err)
	time.Sleep(poolConnLifetime + 50*time.Millisecond)
	first.Release()
	second.Release()
}

// expireByIdle は、待機の上限による破棄が寿命による破棄より多くなり、プールが空になるまで接続を使い捨てます。
func expireByIdle(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	for pool.Stat().MaxIdleDestroyCount() <= pool.Stat().MaxLifetimeDestroyCount() {
		conn, err := pool.Acquire(t.Context())
		require.NoError(t, err)
		conn.Release()
		require.Eventually(t, func() bool { return pool.Stat().TotalConns() == 0 }, 30*time.Second, time.Millisecond)
	}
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

		t.Run("全系列が同じ統計の対応する値をラベル無しで出力する", func(t *testing.T) {
			t.Parallel()

			db := testkit.NewTestDB(t)
			tx, err := db.Begin(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tx.Rollback(context.Background())) })
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			require.Error(t, db.Ping(canceled))
			stat := db.Stats()
			require.Positive(t, stat.AcquiredConns())
			require.Positive(t, stat.CanceledAcquireCount())

			assertStatExported(t, stat)
		})

		t.Run("構築中の接続と寿命切れと待機切れの破棄を取り違えずに出力する", func(t *testing.T) {
			t.Parallel()

			var blocking atomic.Bool
			entered, resume := make(chan struct{}), make(chan struct{})
			pool := newRecyclingPool(t, func(context.Context) error {
				if blocking.CompareAndSwap(true, false) {
					close(entered)
					<-resume
				}

				return nil
			})
			expireByLifetime(t, pool)
			expireByIdle(t, pool)

			blocking.Store(true)
			pinged := make(chan error, 1)
			go func() { pinged <- pool.Ping(context.Background()) }()
			<-entered
			stat := pool.Stat()
			close(resume)
			require.NoError(t, <-pinged)

			require.EqualValues(t, 1, stat.ConstructingConns())
			require.GreaterOrEqual(t, stat.MaxLifetimeDestroyCount(), int64(2))
			require.Greater(t, stat.MaxIdleDestroyCount(), stat.MaxLifetimeDestroyCount())
			assertStatExported(t, stat)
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
