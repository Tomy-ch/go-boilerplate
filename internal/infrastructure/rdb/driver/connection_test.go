package driver

import (
	"context"
	"testing"

	"go-boilerplate/internal/config"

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

			tx, err := db.Begin(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() {
				err := tx.Rollback(context.Background())
				require.NoError(t, err)
			})

			ctx := withTx(context.Background(), tx)
			conn := New(ctx, db)
			assert.Equal(t, tx, conn)
		})

		t.Run("橋渡しとトランザクションの両方があれば、橋渡しを使う", func(t *testing.T) {
			t.Parallel()

			tx, err := db.Begin(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tx.Rollback(context.Background())) })

			b := NewBridge(nil, nil)
			ctx := WithBridge(withTx(context.Background(), tx), b)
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
