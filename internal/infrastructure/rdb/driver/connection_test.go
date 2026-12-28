package driver

import (
	"context"
	"database/sql"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)

	db, err := NewDB(dbCfg, osCfg, dbConnCfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションが存在する場合", func(t *testing.T) {
			t.Parallel()

			manager := NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))

			require.NoError(t, manager.Do(context.Background(), func(ctx context.Context) error {
				tx, ok := ctx.Value(txKey{}).(*sql.Tx)
				require.True(t, ok)
				bridge, ok := New(ctx, db).(*Bridge)
				require.True(t, ok)

				var inTx, bridged string
				require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text").Scan(&inTx))
				require.NoError(t, bridge.QueryRow(ctx, "SELECT pg_current_xact_id()::text").Scan(&bridged))
				assert.Equal(t, inTx, bridged)
				return nil
			}))
		})

		t.Run("橋渡しとトランザクションの両方があれば、橋渡しを使う", func(t *testing.T) {
			t.Parallel()

			b := NewBridge(nil, nil)
			ctx := WithBridge(withTx(context.Background(), &sql.Tx{}), b)
			assert.Same(t, b, New(ctx, db))
		})

		t.Run("トランザクションが存在しない場合", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			conn := New(ctx, db)
			assert.Equal(t, db, conn)
		})
	})
}
