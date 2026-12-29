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

// newLockTimeoutDB は、lock_timeout が connectionLockTimeout の接続を 1 本だけ持つ DB と、その tx の管理を返します。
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

		for name, end := range map[string]error{"確定": nil, "取り消し": errLockTimeoutRollback} {
			t.Run("tx の中だけで効き、"+name+"の後の同じ接続に残らない", func(t *testing.T) {
				t.Parallel()

				db, m := newLockTimeoutDB(t)
				err := m.Do(t.Context(), func(ctx context.Context) error {
					require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), 1234*time.Millisecond))
					assert.Equal(t, "1234ms", showLockTimeout(ctx, t, db))
					return end
				})
				require.ErrorIs(t, err, end)
				assert.Equal(t, connectionLockTimeout, showLockTimeout(t.Context(), t, db))
			})
		}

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

		for name, d := range map[string]time.Duration{
			"待つ時間に上限が無くなる 0":       0,
			"負の時間":                 -time.Second,
			"ミリ秒より細かい時間":           1500 * time.Microsecond,
			"PostgreSQL の上限を超える時間": (math.MaxInt32 + 1) * time.Millisecond,
		} {
			t.Run(name+"は、設定を変えずにエラーにする", func(t *testing.T) {
				t.Parallel()

				db, m := newLockTimeoutDB(t)
				require.NoError(t, m.Do(t.Context(), func(ctx context.Context) error {
					require.ErrorIs(t, SetLocalLockTimeout(Gorm(ctx, db), d), errLockTimeoutRange)
					assert.Equal(t, connectionLockTimeout, showLockTimeout(ctx, t, db))
					return nil
				}))
			})
		}
	})
}

func TestResetLocalLockTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ tx の中で、接続を開いたときの値に戻す", func(t *testing.T) {
			t.Parallel()

			db, m := newLockTimeoutDB(t)
			require.NoError(t, m.Do(t.Context(), func(ctx context.Context) error {
				require.NoError(t, SetLocalLockTimeout(Gorm(ctx, db), time.Second))
				require.NoError(t, ResetLocalLockTimeout(Gorm(ctx, db)))
				assert.Equal(t, connectionLockTimeout, showLockTimeout(ctx, t, db))
				return nil
			}))
		})
	})
}

func Test_execLockTimeout(t *testing.T) {
	t.Parallel()

	db, m := newLockTimeoutDB(t)
	ctx := t.Context()
	ended := endedTxContext(ctx, t, m)
	calls := map[string]func(*gorm.DB) error{
		"設定": func(g *gorm.DB) error { return SetLocalLockTimeout(g, time.Second) },
		"復元": ResetLocalLockTimeout,
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, call := range calls {
			t.Run("tx の外での"+name+"は、エラーになる", func(t *testing.T) {
				t.Parallel()

				require.ErrorIs(t, call(Gorm(ctx, db)), errLockTimeoutOutsideTx)
			})

			t.Run("終わった tx での"+name+"は、エラーになる", func(t *testing.T) {
				t.Parallel()

				require.ErrorIs(t, call(Gorm(ended, db)), sql.ErrTxDone)
			})

			t.Run("ctx が取り消された後の"+name+"は、取り消しのエラーをそのまま返す", func(t *testing.T) {
				t.Parallel()

				canceled, cancel := context.WithCancel(ended)
				cancel()
				assert.Equal(t, context.Canceled, call(Gorm(canceled, db)))
			})
		}
	})
}
