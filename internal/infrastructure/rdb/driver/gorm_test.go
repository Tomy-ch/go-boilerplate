package driver

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

const backendPIDSQL = "SELECT pg_backend_pid()"

func TestGorm(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.Host = "localhost"
		in.Database.StatementTimeout, in.Database.LockTimeout = 7501*time.Millisecond, 3257*time.Millisecond
	})
	dbCfg := config.NewDatabaseConfig(cfg)
	db, err := NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	m := NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の外では、制限時間が設定値の接続を pool から借り、文が終わると返す", func(t *testing.T) {
			t.Parallel()

			outside := newTestDriver(t)
			t.Cleanup(func() { require.NoError(t, outside.Close()) })
			var pid int
			require.NoError(t, Gorm(context.Background(), outside).Raw(backendPIDSQL).Scan(&pid).Error)
			assert.Positive(t, pid)
			assert.Zero(t, outside.Stats().AcquiredConns())

			var settings string
			require.NoError(t, Gorm(context.Background(), db).Raw(timeoutSettingsSQL).Scan(&settings).Error)
			assert.Equal(t, "lock_timeout=3257 client,statement_timeout=7501 client", settings)
		})

		t.Run("tx の中では、制限時間が設定値のまま、橋渡しと同じ接続を使う", func(t *testing.T) {
			t.Parallel()

			var bridged, viaGorm int
			var settings string
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				if err := New(ctx, db).QueryRow(ctx, backendPIDSQL).Scan(&bridged); err != nil {
					return err
				}
				if err := Gorm(ctx, db).Raw(backendPIDSQL).Scan(&viaGorm).Error; err != nil {
					return err
				}
				return Gorm(ctx, db).Raw(timeoutSettingsSQL).Scan(&settings).Error
			}))

			assert.Equal(t, bridged, viaGorm)
			assert.Equal(t, "lock_timeout=3257 client,statement_timeout=7501 client", settings)
		})

		t.Run("tx の中で呼んでも、pool に結んだ元の *gorm.DB は変わらない", func(t *testing.T) {
			t.Parallel()

			before := db.GormDB().Statement.ConnPool
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				g := Gorm(ctx, db)
				assert.IsType(t, &sql.Tx{}, g.Statement.ConnPool)
				assert.Same(t, before, db.GormDB().Statement.ConnPool)
				return g.Error
			}))
		})

		t.Run("= ANY($1) に一覧をそのまま渡せる", func(t *testing.T) {
			t.Parallel()

			var got []string
			err := Gorm(context.Background(), db).
				Raw("SELECT v FROM unnest(ARRAY['a', 'b', 'c']) AS v WHERE v = ANY($1) ORDER BY v", []string{"c", "a"}).
				Scan(&got).Error

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "c"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx が終わった後の ctx では、pool へ戻らず sql.ErrTxDone になる", func(t *testing.T) {
			t.Parallel()

			var ended context.Context
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				ended = ctx
				return nil
			}))

			var pid int
			err := Gorm(ended, db).Raw(backendPIDSQL).Scan(&pid).Error

			require.ErrorIs(t, err, sql.ErrTxDone)
			assert.Zero(t, pid)
		})
	})
}

func Test_openGorm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続を使わずに開き、暗黙の tx・savepoint・文の準備・エラーの変換・GORM のログを使わない", func(t *testing.T) {
			t.Parallel()

			conn := &sql.DB{}
			db, err := openGorm(conn)

			require.NoError(t, err)
			assert.Same(t, conn, db.ConnPool)
			assert.True(t, db.SkipDefaultTransaction)
			assert.True(t, db.DisableNestedTransaction)
			assert.False(t, db.PrepareStmt)
			assert.False(t, db.TranslateError)
			assert.Equal(t, logger.Default.LogMode(logger.Silent), db.Logger)
		})
	})
}
