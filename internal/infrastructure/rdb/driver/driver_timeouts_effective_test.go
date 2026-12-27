package driver

import (
	"testing"
	"time"

	"go-boilerplate/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDBTimeoutsEffectiveOnConnection(t *testing.T) {
	t.Parallel()

	const settingQuery = "SELECT setting, source FROM pg_settings WHERE name = $1"

	openDB := func(t *testing.T, statementTimeout, lockTimeout time.Duration) DatabaseDriver {
		t.Helper()

		cfg := config.MockConfigForTest(t, func(in *config.Loader) {
			in.Database.Host = "localhost"
			in.Database.StatementTimeout = statementTimeout
			in.Database.LockTimeout = lockTimeout
			in.DBConnection.MaxConns = 1
			in.DBConnection.MinConns = 0
		})
		db, err := NewDB(
			config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg),
		)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return db
	}

	readSetting := func(t *testing.T, db DBTX, name string) (string, string) {
		t.Helper()

		var setting, source string
		require.NoError(t, db.QueryRow(t.Context(), settingQuery, name).Scan(&setting, &source))
		return setting, source
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正の値は接続の直後とトランザクションの中で効く", func(t *testing.T) {
			t.Parallel()

			db := openDB(t, 7*time.Second, 3*time.Second)

			statement, _ := readSetting(t, db, "statement_timeout")
			lock, _ := readSetting(t, db, "lock_timeout")
			assert.Equal(t, "7000", statement)
			assert.Equal(t, "3000", lock)

			tx, err := db.Begin(t.Context())
			require.NoError(t, err)
			defer func() { require.NoError(t, tx.Rollback(t.Context())) }()

			statement, _ = readSetting(t, tx, "statement_timeout")
			lock, _ = readSetting(t, tx, "lock_timeout")
			assert.Equal(t, "7000", statement)
			assert.Equal(t, "3000", lock)
		})

		t.Run("0 は接続から値を送らず、DB の側の既定に従う", func(t *testing.T) {
			t.Parallel()

			db := openDB(t, 0, 0)

			_, statementSource := readSetting(t, db, "statement_timeout")
			_, lockSource := readSetting(t, db, "lock_timeout")
			assert.NotEqual(t, "client", statementSource)
			assert.NotEqual(t, "client", lockSource)
		})
	})
}
