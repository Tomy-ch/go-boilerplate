package driver_test

import (
	"context"
	"testing"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/metrics"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
)

// query metrics の低カーディナリティ enum 値。driver パッケージの未公開定数と同値を外部テストで明示する。
const (
	testOperationSelect = "select"
	testStatusSuccess   = "success"
	testStatusError     = "error"
)

// TestTracedDB_QueryMetricsInstrumentation は、実 DB を用いた黒箱テストで、
// recorder（生成モック MockQueryRecorder）にクエリ属性が記録されること、
// および成功/失敗で status / error_class が適切に分類されることを検証する。
// ラベルに SQL 本文やテーブル名が混入しないことも併せて確認する。
func TestTracedDB_QueryMetricsInstrumentation(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)
	obsCfg := config.NewObservabilityConfig(cfg)

	ctrl := gomock.NewController(t)
	mockLogger := mock_logging.NewMockLogger(ctrl)
	mockLogger.EXPECT().Named(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	lf := logging.NewTestLogFieldBuilder(t)

	recorder := mock_driver.NewMockQueryRecorder(ctrl)
	var observed []driver.QueryAttrs
	// db.Exec は逐次実行されるため Observe も逐次呼び出しとなる（追加の排他は不要）。
	recorder.EXPECT().
		Observe(gomock.Any(), gomock.Any()).
		MinTimes(2).
		Do(func(_ context.Context, attrs driver.QueryAttrs) {
			observed = append(observed, attrs)
		})

	tracer := driver.NewQueryTracer(dbCfg, obsCfg, otelpgx.NewTracer(), recorder, mockLogger, lf)

	db, err := driver.NewTracedDB(dbCfg, osCfg, dbConnCfg, tracer)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := driver.WithQueryName(context.Background(), "test.select_one")

	// 正常クエリ。
	_, err = db.Exec(ctx, "SELECT 1")
	require.NoError(t, err)

	// 失敗クエリ。
	_, err = db.Exec(ctx, "SELECT 1 FROM no_such_table_for_test")
	require.Error(t, err)

	require.GreaterOrEqual(t, len(observed), 2)

	var sawSuccess, sawError bool
	for _, attrs := range observed {
		// query_name / operation は明示名・固定 enum のみで、SQL 本文やテーブル名は混入しない。
		assert.Equal(t, "test.select_one", attrs.QueryName)
		assert.Equal(t, testOperationSelect, attrs.Operation)
		assert.NotContains(t, attrs.QueryName, "SELECT")
		assert.NotContains(t, attrs.Operation, "no_such_table_for_test")

		switch attrs.Status {
		case testStatusSuccess:
			sawSuccess = true
			assert.Empty(t, attrs.ErrorClass)
		case testStatusError:
			sawError = true
			assert.NotEmpty(t, attrs.ErrorClass)
		}
	}
	assert.True(t, sawSuccess, "成功クエリの属性が記録されていること")
	assert.True(t, sawError, "失敗クエリの属性が記録されていること")
}

// metricCounts は、指定名のメトリクスの各系列の記録回数を「query_name/operation/指定ラベルの値」ごとに返します。
func metricCounts(t *testing.T, reg *prometheus.Registry, metric, label string) map[string]float64 {
	t.Helper()

	families, err := reg.Gather()
	require.NoError(t, err)

	labelValue := func(m *dto.Metric, name string) string {
		for _, l := range m.GetLabel() {
			if l.GetName() == name {
				return l.GetValue()
			}
		}
		return ""
	}

	counts := map[string]float64{}
	for _, family := range families {
		if family.GetName() != metric {
			continue
		}
		for _, m := range family.GetMetric() {
			key := labelValue(m, "query_name") + "/" + labelValue(m, "operation") + "/" + labelValue(m, label)
			counts[key] = m.GetCounter().GetValue() + float64(m.GetHistogram().GetSampleCount())
		}
	}
	return counts
}

func TestTracedDB_GormQueryNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORMの接続で名前を付けた文を流すと、成功も失敗もクエリごとの名前でPrometheusに記録される", func(t *testing.T) {
			t.Parallel()

			const claimSQL = "SELECT 1 LIMIT $1"
			cfg := config.MockConfigForTest(t)
			dbCfg := config.NewDatabaseConfig(cfg)
			reg := prometheus.NewRegistry()
			tracer := driver.NewQueryTracer(
				dbCfg, config.NewObservabilityConfig(cfg), otelpgx.NewTracer(), metrics.NewQueryRecorder(reg),
				logging.NewTestLogger(t), logging.NewTestLogFieldBuilder(t),
			)
			db, err := driver.NewTracedDB(
				dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer,
			)
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			var got []int
			health := driver.WithQueryName(t.Context(), "test.health_check")
			require.NoError(t, driver.Gorm(health, db).Raw("SELECT 1").Scan(&got).Error)
			claim := driver.WithQueryName(t.Context(), "test.claim")
			require.NoError(t, driver.Gorm(claim, db).Raw(claimSQL, 0).Scan(&got).Error)

			err = driver.Gorm(claim, db).Raw(claimSQL, -1).Scan(&got).Error
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "2201W", pgErr.Code)

			assert.Equal(t,
				map[string]float64{
					"test.health_check/select/success": 1,
					"test.claim/select/success":        1,
					"test.claim/select/error":          1,
				},
				metricCounts(t, reg, "rdb_query_duration_seconds", "status"),
			)
			assert.Equal(t,
				map[string]float64{"test.claim/select/unknown": 1},
				metricCounts(t, reg, "rdb_query_errors_total", "error_class"),
			)
		})
	})
}
