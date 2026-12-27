package txpoc

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type immediateSleeper struct{}

func (immediateSleeper) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func newInternalSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	drv, err := driver.NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	sqlDB, err := driver.OpenSharedSQLDB(drv)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = drv.Close()
	})
	return sqlDB
}

func newInternalManager(t *testing.T, maxAttempts int) *Manager {
	t.Helper()
	return NewManager(newInternalSQLDB(t), Options{
		MaxAttempts: maxAttempts, Sleeper: immediateSleeper{},
		CommitTimeout: time.Second, CleanupTimeout: time.Second,
	})
}

func injected(code string) error {
	return &pgconn.PgError{Code: code}
}

func TestNewManager(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した sql.DB と期限を保持し、計数は 0 から始まる", func(t *testing.T) {
			t.Parallel()
			db := &sql.DB{}
			m := NewManager(db, Options{CommitTimeout: time.Second, CleanupTimeout: 2 * time.Second})
			assert.Same(t, db, m.db)
			assert.Equal(t, time.Second, m.opts.CommitTimeout)
			assert.Equal(t, 2*time.Second, m.opts.CleanupTimeout)
			assert.Equal(t, Counters{}, m.Counters())
		})
	})
}

func TestTxFromContext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Manager が載せた tx を取り出す", func(t *testing.T) {
			t.Parallel()
			tx := &sql.Tx{}
			got, ok := TxFromContext(context.WithValue(context.Background(), txKey{}, tx))
			assert.True(t, ok)
			assert.Same(t, tx, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx が無ければ false", func(t *testing.T) {
			t.Parallel()
			_, ok := TxFromContext(context.Background())
			assert.False(t, ok)
		})
	})
}

func TestManager_Counters(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試行と接続の取得を数える", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 3)
			var n atomic.Int32
			require.NoError(t, m.Do(context.Background(), func(context.Context) error {
				if n.Add(1) == 1 {
					return injected("40001")
				}
				return nil
			}))
			assert.Equal(t, Counters{Attempts: 2, ConnCalls: 2}, m.Counters())
		})
	})
}

func TestManager_Do(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fn に tx を載せて実行し確定する", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				tx, ok := TxFromContext(ctx)
				require.True(t, ok)
				_, err := tx.ExecContext(ctx, "SELECT 1")
				return err
			}))
		})

		t.Run("入れ子の呼び出しは外側の tx で 1 回だけ実行する", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			var calls int
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				return m.Do(ctx, func(context.Context) error {
					calls++
					return nil
				})
			}))
			assert.Equal(t, 1, calls)
			assert.Equal(t, int64(1), m.Counters().Attempts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた後は実行せずに ErrManagerClosed", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			require.NoError(t, m.Close(context.Background()))
			err := m.Do(context.Background(), func(context.Context) error {
				t.Fatal("fn が呼ばれた")
				return nil
			})
			require.ErrorIs(t, err, ErrManagerClosed)
		})

		t.Run("再試行の上限に達したら既存の分類で返す", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 2)
			err := m.Do(context.Background(), func(context.Context) error { return injected("40P01") })
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int64(2), m.Counters().Attempts)
		})
	})
}

func TestManager_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中の tx が終わるのを待ってから返る", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			started, release := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- m.Do(context.Background(), func(context.Context) error {
					close(started)
					<-release
					return nil
				})
			}()
			<-started

			closed := make(chan error, 1)
			go func() { closed <- m.Close(context.Background()) }()
			select {
			case err := <-closed:
				t.Fatalf("実行中の tx を待たずに返った: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			close(release)
			require.NoError(t, <-done)
			require.NoError(t, <-closed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限までに終わらなければエラーを返す", func(t *testing.T) {
			t.Parallel()
			m := &Manager{}
			m.running.Add(1)
			defer m.running.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			require.ErrorIs(t, m.Close(ctx), context.DeadlineExceeded)
		})
	})
}

func TestManager_enter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いていれば実行中に数えて true", func(t *testing.T) {
			t.Parallel()
			m := &Manager{}
			assert.True(t, m.enter())
			m.running.Done()
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていれば false", func(t *testing.T) {
			t.Parallel()
			m := &Manager{closed: true}
			assert.False(t, m.enter())
		})
	})
}

func TestManager_doOnce(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 回分の tx を実行して確定する", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			require.NoError(t, m.doOnce(context.Background(), func(context.Context) error { return nil }))
			assert.Equal(t, Counters{Attempts: 1, ConnCalls: 1}, m.Counters())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fn のエラーは正規化せず生のまま返す", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			cause := injected("40001")
			err := m.doOnce(context.Background(), func(context.Context) error { return cause })
			assert.Same(t, cause, err)
		})

		t.Run("fn の後に要求がキャンセルされていれば未送信として返す", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			ctx, cancel := context.WithCancel(context.Background())
			err := m.doOnce(ctx, func(context.Context) error {
				cancel()
				return nil
			})
			assert.Equal(t, OutcomeNotSent, ClassifyCommitError(err))
			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run("GORM を開けなければ fn を呼ばずに rollback して接続を返す", func(t *testing.T) {
			t.Parallel()
			db := newInternalSQLDB(t)
			m := NewManager(db, Options{CommitTimeout: time.Second, CleanupTimeout: time.Second})
			errOpen := xerrors.New("open")
			var opened gorm.ConnPool
			m.openGorm = func(conn gorm.ConnPool, _ *gorm.Config) (*gorm.DB, error) {
				opened = conn
				return nil, errOpen
			}
			var reached atomic.Int32

			err := m.doOnce(context.Background(), func(context.Context) error {
				reached.Add(1)
				return nil
			})

			require.ErrorIs(t, err, errOpen)
			assert.Equal(t, int32(0), reached.Load())
			_, execErr := opened.ExecContext(context.Background(), "SELECT 1")
			require.ErrorIs(t, execErr, sql.ErrTxDone)
			assert.Equal(t, 0, db.Stats().InUse)
		})

		t.Run("接続を取れなければ失敗する", func(t *testing.T) {
			t.Parallel()
			db := newInternalSQLDB(t)
			require.NoError(t, db.Close())
			m := NewManager(db, Options{CommitTimeout: time.Second, CleanupTimeout: time.Second})
			err := m.doOnce(context.Background(), func(context.Context) error { return nil })
			require.Error(t, err)
			assert.Contains(t, err.Error(), "database is closed")
			assert.Equal(t, int64(1), m.Counters().ConnCalls)
		})
	})
}

func TestManager_begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要求が生きていれば tx を返す", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			conn, err := m.db.Conn(context.Background())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			mctx, mcancel := context.WithCancel(context.Background())
			defer mcancel()

			tx, err := m.begin(context.Background(), mctx, mcancel, conn)
			require.NoError(t, err)
			require.NoError(t, tx.Rollback())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要求がキャンセル済みなら業務へ進まず未送信のキャンセルを返す", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			conn, err := m.db.Conn(context.Background())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			mctx, mcancel := context.WithCancel(context.WithoutCancel(ctx))
			defer mcancel()

			tx, err := m.begin(ctx, mctx, mcancel, conn)
			assert.Nil(t, tx)
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, OutcomeNotSent, ClassifyCommitError(err))
		})
	})
}

func TestManager_commit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定できれば nil", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			mctx, mcancel := context.WithCancel(context.Background())
			defer mcancel()
			tx, err := m.db.BeginTx(mctx, nil)
			require.NoError(t, err)
			require.NoError(t, m.commit(mcancel, tx))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した文を含む tx の確定は rollback の確定で、不明にしない", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			mctx, mcancel := context.WithCancel(context.Background())
			defer mcancel()
			tx, err := m.db.BeginTx(mctx, nil)
			require.NoError(t, err)
			_, _ = tx.ExecContext(context.Background(), "SELECT 1/0")

			err = m.commit(mcancel, tx)
			require.Error(t, err)
			assert.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
		})
	})
}

func TestManager_rollback(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx を終わらせる", func(t *testing.T) {
			t.Parallel()
			m := newInternalManager(t, 1)
			mctx, mcancel := context.WithCancel(context.Background())
			defer mcancel()
			tx, err := m.db.BeginTx(mctx, nil)
			require.NoError(t, err)

			m.rollback(mcancel, tx)

			require.ErrorIs(t, tx.Commit(), sql.ErrTxDone)
		})
	})
}
