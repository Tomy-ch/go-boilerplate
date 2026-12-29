package driver

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func TestDBTimeoutsEffectiveOnConnection(t *testing.T) {
	t.Parallel()

	const settingQuery = "SELECT setting, source FROM pg_settings WHERE name = $1"

	newCfg := func(t *testing.T, statementTimeout, lockTimeout time.Duration) config.Config {
		t.Helper()

		return config.MockConfigForTest(t, func(in *config.Loader) {
			in.Database.Host = "localhost"
			in.Database.StatementTimeout = statementTimeout
			in.Database.LockTimeout = lockTimeout
			in.DBConnection.MaxConns = 1
			in.DBConnection.MinConns = 0
		})
	}

	openDB := func(t *testing.T, cfg config.Config) DatabaseDriver {
		t.Helper()

		db, err := NewDB(
			config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg),
		)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return db
	}

	readSetting := func(t *testing.T, db rowQuerier, name string) (string, string) {
		t.Helper()

		var setting, source string
		require.NoError(t, db.QueryRow(t.Context(), settingQuery, name).Scan(&setting, &source))
		return setting, source
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正の値は接続の直後とトランザクションの中で効く", func(t *testing.T) {
			t.Parallel()

			db := openDB(t, newCfg(t, 7501*time.Millisecond, 3257*time.Millisecond))

			statement, statementSource := readSetting(t, db, "statement_timeout")
			lock, lockSource := readSetting(t, db, "lock_timeout")
			assert.Equal(t, "7501", statement)
			assert.Equal(t, "3257", lock)
			assert.Equal(t, "client", statementSource)
			assert.Equal(t, "client", lockSource)

			tx, err := db.Begin(t.Context())
			require.NoError(t, err)
			defer func() { require.NoError(t, tx.Rollback(t.Context())) }()

			statement, _ = readSetting(t, tx, "statement_timeout")
			lock, _ = readSetting(t, tx, "lock_timeout")
			assert.Equal(t, "7501", statement)
			assert.Equal(t, "3257", lock)
		})

		t.Run("設定したタイムゾーンは接続の直後とトランザクションの中で効く", func(t *testing.T) {
			t.Parallel()

			const timeZone = "Pacific/Kiritimati"
			db := openDB(t, config.MockConfigForTest(t, func(in *config.Loader) {
				in.OS.Timezone = timeZone
				in.Database.Host = "localhost"
				in.DBConnection.MaxConns = 1
				in.DBConnection.MinConns = 0
			}))

			setting, source := readSetting(t, db, "TimeZone")
			assert.Equal(t, timeZone, setting)
			assert.Equal(t, "client", source)

			tx, err := db.Begin(t.Context())
			require.NoError(t, err)
			defer func() { require.NoError(t, tx.Rollback(t.Context())) }()

			setting, _ = readSetting(t, tx, "TimeZone")
			assert.Equal(t, timeZone, setting)
		})

		t.Run("0 は上限を指定しない接続と同じ値と設定元になる", func(t *testing.T) {
			t.Parallel()

			cfg := newCfg(t, 0, 0)
			db := openDB(t, cfg)

			dsn := DSNWithTimeZoneString(config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg))
			plain, err := pgx.Connect(t.Context(), dsn)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, plain.Close(context.WithoutCancel(t.Context()))) })

			for _, name := range []string{"statement_timeout", "lock_timeout"} {
				wantSetting, wantSource := readSetting(t, plain, name)
				require.NotEqual(t, "client", wantSource, name)
				setting, source := readSetting(t, db, name)
				assert.Equal(t, wantSetting, setting, name)
				assert.Equal(t, wantSource, source, name)
			}
		})
	})
}
