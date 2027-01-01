package driver

import (
	"testing"
	"time"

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
	t.Run("期限付きの接続では遅いSQLだけ対象にする", func(t *testing.T) {
		t.Parallel()
		cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
		require.NoError(t, err)
		configureExplainPool(cfg, time.Now().Add(time.Hour), 500*time.Millisecond)

		require.NoError(t, cfg.BeforeConnect(t.Context(), cfg.ConnConfig))
		assert.Equal(t, "500", cfg.ConnConfig.RuntimeParams[explainDurationParam])
		assert.Equal(t, "off", cfg.ConnConfig.RuntimeParams["auto_explain.log_timing"])
		assert.Equal(t, "on", cfg.ConnConfig.RuntimeParams["auto_explain.log_buffers"])
	})
	t.Run("期限後の接続には設定を送らない", func(t *testing.T) {
		t.Parallel()
		cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
		require.NoError(t, err)
		configureExplainPool(cfg, time.Now().Add(-time.Second), 500*time.Millisecond)

		require.NoError(t, cfg.BeforeConnect(t.Context(), cfg.ConnConfig))
		assert.NotContains(t, cfg.ConnConfig.RuntimeParams, explainDurationParam)
	})
}
