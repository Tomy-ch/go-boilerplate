package driver

import (
	"maps"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_applyExplainSettings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの接続設定を保ち、実測とバッファ情報をJSONで記録する", func(t *testing.T) {
			t.Parallel()

			cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
			require.NoError(t, err)
			cfg.ConnConfig.RuntimeParams = map[string]string{"statement_timeout": "30000"}

			applyExplainSettings(cfg.ConnConfig, time.Time{}, 500*time.Millisecond)

			assert.Equal(t, map[string]string{
				"statement_timeout":                     "30000",
				"auto_explain.log_min_duration":         "0",
				"auto_explain.log_analyze":              "on",
				"auto_explain.log_buffers":              "on",
				"auto_explain.log_parameter_max_length": "0",
				"auto_explain.log_format":               "json",
				"auto_explain.log_level":                "log",
			}, cfg.ConnConfig.RuntimeParams)
		})
	})
}

func Test_configureExplainPool(t *testing.T) {
	t.Parallel()
	base := time.Date(2027, time.January, 2, 0, 0, 0, 0, time.UTC)
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限付きの接続では遅いSQLだけ対象にする", func(t *testing.T) {
			t.Parallel()
			cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
			require.NoError(t, err)
			deadline := base.Add(time.Minute).Format(time.RFC3339)
			require.NoError(t, configureExplainPool(cfg, deadline, 500*time.Millisecond, func() time.Time { return base }))

			require.NoError(t, cfg.BeforeConnect(t.Context(), cfg.ConnConfig))
			assert.Equal(t, "500", cfg.ConnConfig.RuntimeParams[explainDurationParam])
			assert.Equal(t, "off", cfg.ConnConfig.RuntimeParams["auto_explain.log_timing"])
			assert.Equal(t, "on", cfg.ConnConfig.RuntimeParams["auto_explain.log_buffers"])
		})

		t.Run("期限後の新規接続には設定を送らない", func(t *testing.T) {
			t.Parallel()
			cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
			require.NoError(t, err)
			before := maps.Clone(cfg.ConnConfig.RuntimeParams)
			deadline := base.Format(time.RFC3339)
			require.NoError(t, configureExplainPool(cfg, deadline, 500*time.Millisecond, func() time.Time { return base }))

			require.NoError(t, cfg.BeforeConnect(t.Context(), cfg.ConnConfig))
			assert.Equal(t, before, cfg.ConnConfig.RuntimeParams)
		})

		t.Run("期限を迎えた診断接続を再貸出せず通常接続に切り替える", func(t *testing.T) {
			t.Parallel()
			dbCfg, osCfg, _ := newMeasurementConfigs(t)
			cfg, err := pgxpool.ParseConfig(DSNWithTimeZoneString(dbCfg, osCfg))
			require.NoError(t, err)
			cfg.MaxConns = 1
			cfg.MinConns = 0
			now := base
			until := base.Add(time.Minute)
			require.NoError(t, configureExplainPool(cfg, until.Format(time.RFC3339), 500*time.Millisecond, func() time.Time { return now }))
			cfg.BeforeConnect = nil
			cfg.AfterConnect = nil

			pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
			require.NoError(t, err)
			t.Cleanup(pool.Close)

			active, err := pool.Acquire(t.Context())
			require.NoError(t, err)
			old := active.Conn().PgConn()
			pid := old.PID()
			old.CustomData()[explainConnectionKey] = true
			active.Release()

			now = until
			normal, err := pool.Acquire(t.Context())
			require.NoError(t, err)
			defer normal.Release()
			assert.NotEqual(t, pid, normal.Conn().PgConn().PID())
			assert.NotContains(t, normal.Conn().PgConn().CustomData(), explainConnectionKey)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正な期限はプールの設定を変更せずに拒否する", func(t *testing.T) {
			t.Parallel()
			cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
			require.NoError(t, err)

			require.ErrorContains(t, configureExplainPool(cfg, "tomorrow", time.Millisecond, time.Now), "DB_EXPLAIN_UNTIL")
			assert.Nil(t, cfg.BeforeConnect)
		})

		t.Run("拡張がロードされていない接続を診断接続として貸し出さない", func(t *testing.T) {
			t.Parallel()
			dbCfg, osCfg, _ := newMeasurementConfigs(t)
			cfg, err := pgxpool.ParseConfig(DSNWithTimeZoneString(dbCfg, osCfg))
			require.NoError(t, err)
			conn, err := pgx.ConnectConfig(t.Context(), cfg.ConnConfig)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close(t.Context())) }()
			var loaded bool
			require.NoError(
				t,
				conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_catalog.pg_settings WHERE name = 'auto_explain.log_min_duration')").
					Scan(&loaded),
			)
			if loaded {
				t.Skip("PostgreSQL が auto_explain を事前ロードしているため、未ロードの接続を検証できない")
			}

			require.NoError(t, configureExplainPool(cfg, "", 0, time.Now))
			require.NoError(t, cfg.BeforeConnect(t.Context(), cfg.ConnConfig))
			diagnostic, err := pgx.ConnectConfig(t.Context(), cfg.ConnConfig)
			require.NoError(t, err)
			defer func() { require.NoError(t, diagnostic.Close(t.Context())) }()

			require.ErrorIs(t, cfg.AfterConnect(t.Context(), diagnostic), errAutoExplainNotLoaded)
			assert.NotContains(t, diagnostic.PgConn().CustomData(), explainConnectionKey)
		})
	})
}
