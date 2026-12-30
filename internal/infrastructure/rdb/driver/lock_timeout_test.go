package driver

import (
	"context"
	"database/sql"
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const connectionLockTimeout = "3257ms"

var errLockTimeoutRollback = xerrors.New("rollback for test")

func newLockTimeoutDB(t *testing.T) (DatabaseDriver, tx.Manager) {
	t.Helper()

	want, err := time.ParseDuration(connectionLockTimeout)
	require.NoError(t, err)
	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.Host = "localhost"
		in.Database.LockTimeout = want
		in.DBConnection.MaxConns, in.DBConnection.MinConns = 1, 0
	})
	dbCfg := config.NewDatabaseConfig(cfg)
	db, err := NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db, NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
}

func showLockTimeout(ctx context.Context, t *testing.T, db DatabaseDriver) string {
	t.Helper()

	var got string
	require.NoError(t, Gorm(ctx, db).Raw("SHOW lock_timeout").Scan(&got).Error)
	return got
}

func TestSetLocalLockTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の中だけで効き、確定の後の同じ接続に残らない", func(t *testing.T) {
			t.Parallel()
			requireLocalLockTimeout(t, nil)
		})

		t.Run("tx の中だけで効き、取り消しの後の同じ接続に残らない", func(t *testing.T) {
			t.Parallel()
			requireLocalLockTimeout(t, errLockTimeoutRollback)
		})

		t.Run("いちばん短い時間といちばん長い時間を設定できる", func(t *testing.T) {
			t.Parallel()

			db, m := newLockTimeoutDB(t)
			require.NoError(t, m.Do(t.Context(), func(ctx context.Context) error {
				require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), time.Millisecond))
				assert.Equal(t, "1ms", showLockTimeout(ctx, t, db))
				require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), math.MaxInt32*time.Millisecond))
				assert.Equal(t, "2147483647ms", showLockTimeout(ctx, t, db))
				return nil
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待つ時間に上限が無くなる 0は、設定を変えずにエラーにする", func(t *testing.T) {
			t.Parallel()
			requireRefusedLockTimeout(t, 0)
		})

		t.Run("負の時間は、設定を変えずにエラーにする", func(t *testing.T) {
			t.Parallel()
			requireRefusedLockTimeout(t, -time.Second)
		})

		t.Run("ミリ秒より細かい時間は、設定を変えずにエラーにする", func(t *testing.T) {
			t.Parallel()
			requireRefusedLockTimeout(t, 1500*time.Microsecond)
		})

		t.Run("PostgreSQL の上限を超える時間は、設定を変えずにエラーにする", func(t *testing.T) {
			t.Parallel()
			requireRefusedLockTimeout(t, (math.MaxInt32+1)*time.Millisecond)
		})
	})
}

func requireLocalLockTimeout(t *testing.T, end error) {
	t.Helper()

	db, m := newLockTimeoutDB(t)
	err := m.Do(t.Context(), func(ctx context.Context) error {
		require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), 1234*time.Millisecond))
		assert.Equal(t, "1234ms", showLockTimeout(ctx, t, db))
		return end
	})
	require.ErrorIs(t, err, end)
	assert.Equal(t, connectionLockTimeout, showLockTimeout(t.Context(), t, db))
}

func requireRefusedLockTimeout(t *testing.T, d time.Duration) {
	t.Helper()

	db, m := newLockTimeoutDB(t)
	require.NoError(t, m.Do(t.Context(), func(ctx context.Context) error {
		require.ErrorIs(t, SetLocalLockTimeout(Gorm(ctx, db), d), errLockTimeoutRange)
		assert.Equal(t, connectionLockTimeout, showLockTimeout(ctx, t, db))
		return nil
	}))
}

func TestResetLocalLockTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の中では接続を開いたときの値に戻し、接続そのものの設定は変えない", func(t *testing.T) {
			t.Parallel()

			db, m := newLockTimeoutDB(t)
			require.NoError(t, Gorm(t.Context(), db).Exec("SET lock_timeout = '5s'").Error)
			require.NoError(t, m.Do(t.Context(), func(ctx context.Context) error {
				require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), time.Second))
				require.NoError(t, ResetLocalLockTimeout(Gorm(ctx, db)))
				assert.Equal(t, connectionLockTimeout, showLockTimeout(ctx, t, db))
				return nil
			}))
			assert.Equal(t, "5s", showLockTimeout(t.Context(), t, db))
		})
	})
}

func Test_execLockTimeout(t *testing.T) {
	t.Parallel()

	db, m := newLockTimeoutDB(t)
	ctx := t.Context()
	ended := endedTxContext(ctx, t, m)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	set := func(g *gorm.DB) error { return SetLocalLockTimeout(g, time.Second) }

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の外での設定は、エラーになる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, set(Gorm(ctx, db)), errLockTimeoutOutsideTx)
		})

		t.Run("tx の外での復元は、エラーになる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, ResetLocalLockTimeout(Gorm(ctx, db)), errLockTimeoutOutsideTx)
		})

		t.Run("終わった tx での設定は、エラーになる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, set(Gorm(ended, db)), sql.ErrTxDone)
		})

		t.Run("終わった tx での復元は、エラーになる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, ResetLocalLockTimeout(Gorm(ended, db)), sql.ErrTxDone)
		})

		t.Run("ctx が取り消された後は、tx の外でも、取り消しのエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, set(Gorm(canceled, db)), context.Canceled)
		})
	})
}
