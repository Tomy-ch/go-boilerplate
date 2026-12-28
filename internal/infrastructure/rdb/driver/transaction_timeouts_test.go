package driver

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const timeoutSettingsSQL = `SELECT string_agg(name || '=' || setting || ' ' || source, ',' ORDER BY name)
	FROM pg_settings WHERE name IN ('statement_timeout', 'lock_timeout')`

func TestTransactionTimeouts(t *testing.T) {
	t.Parallel()

	inTx := func(t *testing.T, statement, lock time.Duration) (string, string, []string) {
		t.Helper()

		cfg := config.MockConfigForTest(t, func(in *config.Loader) {
			in.Database.Host = "localhost"
			in.Database.StatementTimeout, in.Database.LockTimeout = statement, lock
		})
		dbCfg := config.NewDatabaseConfig(cfg)
		db, err := NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })

		var bridged, direct string
		viaGorm := make([]string, 2)
		m := NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
		require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
			if err := New(ctx, db).QueryRow(ctx, timeoutSettingsSQL).Scan(&bridged); err != nil {
				return err
			}
			tx, ok := ctx.Value(txKey{}).(*sql.Tx)
			require.True(t, ok)
			if err := tx.QueryRowContext(ctx, timeoutSettingsSQL).Scan(&direct); err != nil {
				return err
			}
			return Gorm(ctx, db).Raw(timeoutSettingsSQL).Scan(&viaGorm[0]).Error
		}))
		require.NoError(t, Gorm(context.Background(), db).Raw(timeoutSettingsSQL).Scan(&viaGorm[1]).Error)
		return bridged, direct, viaGorm
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定した値が、橋渡し・*sql.Tx・tx の中と外の GORM のどれでも接続の値になる", func(t *testing.T) {
			t.Parallel()

			bridged, direct, viaGorm := inTx(t, 7501*time.Millisecond, 3257*time.Millisecond)

			want := "lock_timeout=3257 client,statement_timeout=7501 client"
			assert.Equal(t, want, bridged)
			assert.Equal(t, want, direct)
			assert.Equal(t, []string{want, want}, viaGorm)
		})

		t.Run("0 なら、何も指定しない接続と同じ値と設定元になる", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
			conn, err := pgx.Connect(context.Background(),
				DSNWithTimeZoneString(config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg)))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })
			var want string
			require.NoError(t, conn.QueryRow(context.Background(), timeoutSettingsSQL).Scan(&want))

			bridged, direct, viaGorm := inTx(t, 0, 0)

			assert.Equal(t, want, bridged)
			assert.Equal(t, want, direct)
			assert.Equal(t, []string{want, want}, viaGorm)
		})
	})
}
