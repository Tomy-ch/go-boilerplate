package driver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const backendPIDSQL = "SELECT pg_backend_pid()"

// endedTxContext は、m が fn を 1 回だけ呼んだことを確かめ、その終わった tx の ctx を返します。
func endedTxContext(parent context.Context, t *testing.T, m tx.Manager) context.Context {
	t.Helper()

	ended := make(chan context.Context, 1)
	require.NoError(t, m.Do(parent, func(ctx context.Context) error {
		select {
		case ended <- ctx:
			return nil
		default:
			return xerrors.New("fn was called more than once")
		}
	}))
	require.Len(t, ended, 1)
	return <-ended
}

func TestGorm(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	db, err := NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	m := NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の外では、接続を pool から借り、文が終わると返す", func(t *testing.T) {
			t.Parallel()

			outside := newTestDriver(t)
			t.Cleanup(func() { require.NoError(t, outside.Close()) })
			var pid int
			require.NoError(t, Gorm(context.Background(), outside).Raw(backendPIDSQL).Scan(&pid).Error)
			assert.Positive(t, pid)
			assert.Zero(t, outside.Stats().AcquiredConns())
		})

		t.Run("tx の中では、*sql.Tx と同じ接続を使う", func(t *testing.T) {
			t.Parallel()

			var direct, viaGorm int
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				tx, ok := ctx.Value(txKey{}).(*sql.Tx)
				require.True(t, ok)
				if err := tx.QueryRowContext(ctx, backendPIDSQL).Scan(&direct); err != nil {
					return err
				}
				return Gorm(ctx, db).Raw(backendPIDSQL).Scan(&viaGorm).Error
			}))

			assert.Positive(t, direct)
			assert.Equal(t, direct, viaGorm)
		})

		t.Run("tx の中で呼んでも、pool に結んだ元の *gorm.DB は変わらない", func(t *testing.T) {
			t.Parallel()

			before := db.GormPool().db.Statement.ConnPool
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				g := Gorm(ctx, db)
				assert.IsType(t, &sql.Tx{}, g.Statement.ConnPool)
				assert.Same(t, before, db.GormPool().db.Statement.ConnPool)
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

		requireNoMatch := func(t *testing.T, ids []int64) {
			t.Helper()

			got := int64(7)
			res := Gorm(context.Background(), db).Raw("SELECT 1::bigint WHERE 1 = ANY($1::bigint[])", ids).Scan(&got)

			require.NoError(t, res.Error)
			assert.Zero(t, res.RowsAffected)
			assert.Equal(t, int64(7), got)
		}
		t.Run("= ANY($1) に空の一覧を渡すと、0 行になり、Scan は受け取る変数を変えない", func(t *testing.T) {
			t.Parallel()
			requireNoMatch(t, []int64{})
		})
		t.Run("= ANY($1) に nil を渡すと、0 行になり、Scan は受け取る変数を変えない", func(t *testing.T) {
			t.Parallel()
			requireNoMatch(t, nil)
		})

		t.Run("同じ番号を繰り返しても引数は番号ごとに 1 つで、型のある nil は NULL になる", func(t *testing.T) {
			t.Parallel()

			const sql = "SELECT $1::text IS NULL AND $2::text = 'a' AND $1::text IS NOT DISTINCT FROM NULL"
			var missing *string
			var got bool
			require.NoError(t, Gorm(context.Background(), db).Raw(sql, missing, "a").Take(&got).Error)
			assert.True(t, got)
		})

		t.Run("RETURNING の 1 行を Take で受け取り、0 行なら gorm.ErrRecordNotFound になる", func(t *testing.T) {
			t.Parallel()

			var got int64
			var missed error
			require.NoError(t, m.Do(context.Background(), func(ctx context.Context) error {
				g := Gorm(ctx, db)
				if err := g.Exec("CREATE TEMP TABLE fixed_sql_returning (id bigint) ON COMMIT DROP").Error; err != nil {
					return err
				}
				if err := g.Raw("INSERT INTO fixed_sql_returning VALUES ($1) RETURNING id", 3).Take(&got).Error; err != nil {
					return err
				}
				var none int64
				missed = g.Raw("UPDATE fixed_sql_returning SET id = 4 WHERE id = $1 RETURNING id", 9).Take(&none).Error
				return nil
			}))

			assert.Equal(t, int64(3), got)
			require.ErrorIs(t, missed, gorm.ErrRecordNotFound)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値を受け取れない Scan の失敗は、列の番号だけの文に直せる", func(t *testing.T) {
			t.Parallel()

			var n int
			err := Gorm(t.Context(), sharedTestDriver(t)).Raw("SELECT 'valuemark' AS code").Row().Scan(&n)

			require.Error(t, err)
			text := pgerror.SafeError(err).Error()
			require.Zero(t, strings.Count(text, "valuemark"), "読み取った値が文に出た")
			assert.Equal(t, "sql: Scan error on column index 0", text)
		})

		t.Run("tx が終わった後の ctx では、pool へ戻らず sql.ErrTxDone になる", func(t *testing.T) {
			t.Parallel()

			ended := endedTxContext(context.Background(), t, m)

			var pid int
			err := Gorm(ended, db).Raw(backendPIDSQL).Scan(&pid).Error

			require.ErrorIs(t, err, sql.ErrTxDone)
			assert.Zero(t, pid)
		})

		t.Run("tx の後に取り消された ctx では、pool へ戻らず ctx のエラーになる", func(t *testing.T) {
			t.Parallel()

			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			ended := endedTxContext(parent, t, m)
			cancel()

			var pid int
			err := Gorm(ended, db).Raw(backendPIDSQL).Scan(&pid).Error

			require.ErrorIs(t, err, context.Canceled)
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
			pool, err := openGorm(conn)

			require.NoError(t, err)
			db := pool.db
			assert.Same(t, conn, db.ConnPool)
			assert.True(t, db.SkipDefaultTransaction)
			assert.True(t, db.DisableNestedTransaction)
			assert.False(t, db.PrepareStmt)
			assert.False(t, db.TranslateError)
			assert.Same(t, logger.Discard, db.Logger)
		})

		t.Run("どの種類の文にも、ctx のエラーを残すコールバックを付ける", func(t *testing.T) {
			t.Parallel()

			pool, err := openGorm(&sql.DB{})

			require.NoError(t, err)
			callbacks := pool.db.Callback()
			assert.NotNil(t, callbacks.Create().Get(contextErrorCallback))
			assert.NotNil(t, callbacks.Query().Get(contextErrorCallback))
			assert.NotNil(t, callbacks.Update().Get(contextErrorCallback))
			assert.NotNil(t, callbacks.Delete().Get(contextErrorCallback))
			assert.NotNil(t, callbacks.Row().Get(contextErrorCallback))
			assert.NotNil(t, callbacks.Raw().Get(contextErrorCallback))
		})
	})
}

func Test_keepContextError(t *testing.T) {
	t.Parallel()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx が終わっていれば、ErrBadConn に ctx のエラーを重ねる", func(t *testing.T) {
			t.Parallel()

			db := &gorm.DB{Error: driver.ErrBadConn, Statement: &gorm.Statement{Context: canceled}}
			keepContextError(db)

			require.ErrorIs(t, db.Error, context.Canceled)
			require.ErrorIs(t, db.Error, driver.ErrBadConn)
		})

		t.Run("もう重ねてあれば、二度は重ねない", func(t *testing.T) {
			t.Parallel()

			joined := xerrors.Join(context.Canceled, driver.ErrBadConn)
			db := &gorm.DB{Error: joined, Statement: &gorm.Statement{Context: canceled}}
			keepContextError(db)

			assert.Equal(t, joined, db.Error)
		})

		t.Run("ctx が生きていれば、ErrBadConn のまま変えない", func(t *testing.T) {
			t.Parallel()

			db := &gorm.DB{Error: driver.ErrBadConn, Statement: &gorm.Statement{Context: context.Background()}}
			keepContextError(db)

			assert.Equal(t, driver.ErrBadConn, db.Error)
		})

		t.Run("ErrBadConn でなければ、ctx が終わっていても変えない", func(t *testing.T) {
			t.Parallel()

			db := &gorm.DB{Error: sql.ErrTxDone, Statement: &gorm.Statement{Context: canceled}}
			keepContextError(db)

			assert.Equal(t, sql.ErrTxDone, db.Error)
		})
	})
}
