package testkit

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scanOne[T any](ctx context.Context, t *testing.T, db driver.DatabaseDriver, query string) T {
	t.Helper()

	var v T
	require.NoError(t, driver.Gorm(ctx, db).Raw(query).Scan(&v).Error)

	return v
}

func endedTx(t *testing.T, db driver.DatabaseDriver) context.Context {
	t.Helper()

	ctx, rollback := openTx(t.Context(), t, db)
	rollback()

	return context.WithoutCancel(ctx)
}

func TestSetLocal(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションの間だけ設定を変え、確定した後の接続には残さない", func(t *testing.T) {
			t.Parallel()

			observed := NewObservedTestDB(t, func(ObservedQuery) {},
				func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1 })
			txm := driver.NewTransactionManager(
				observed, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
			)

			var during string
			require.NoError(t, txm.Do(t.Context(), func(ctx context.Context) error {
				if err := SetLocal(ctx, observed, "search_path", "pg_catalog"); err != nil {
					return err
				}

				return driver.Gorm(ctx, observed).Raw("SHOW search_path").Scan(&during).Error
			}))

			assert.Equal(t, "pg_catalog", during)
			assert.NotEqual(t, "pg_catalog", scanOne[string](t.Context(), t, observed, "SHOW search_path"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定できない値の場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)

			require.Error(t, SetLocal(ctx, db, "lock_timeout", "not-a-duration"))
		})
	})
}

func TestTruncateCascade(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)
	createTables := func(ctx context.Context, t *testing.T) {
		t.Helper()
		require.NoError(t, driver.Gorm(ctx, db).Exec(
			`CREATE TEMP TABLE "Truncate Parent" (id int PRIMARY KEY) ON COMMIT DROP;
			CREATE TEMP TABLE truncate_child (parent_id int REFERENCES "Truncate Parent" (id)) ON COMMIT DROP;
			INSERT INTO "Truncate Parent" VALUES (1);
			INSERT INTO truncate_child VALUES (1)`,
		).Error)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用が要る名前の表と、それを参照する表を空にする", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			createTables(ctx, t)

			require.NoError(t, TruncateCascade(ctx, db, "Truncate Parent"))

			assert.Zero(t, scanOne[int](ctx, t, db, `SELECT count(*) FROM "Truncate Parent"`))
			assert.Zero(t, scanOne[int](ctx, t, db, "SELECT count(*) FROM truncate_child"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の名前に続けて書いた文は、名前の一部として扱い、実行しない", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			createTables(ctx, t)
			restore, err := Savepoint(ctx, db)
			require.NoError(t, err)

			err = TruncateCascade(ctx, db, "truncate_child; DROP TABLE truncate_child; --")

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "42P01", pgErr.Code)
			require.NoError(t, restore())
			assert.Equal(t, 1, scanOne[int](ctx, t, db, "SELECT count(*) FROM truncate_child"))
		})
	})
}

func TestSavepoint(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("戻すと、後の書き込みと失敗だけが消え、前の書き込みは残る", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			require.NoError(t, driver.Gorm(ctx, db).Exec("CREATE TEMP TABLE savepoint_rows (n int) ON COMMIT DROP").Error)
			require.NoError(t, driver.Gorm(ctx, db).Exec("INSERT INTO savepoint_rows VALUES (1)").Error)

			restore, err := Savepoint(ctx, db)
			require.NoError(t, err)
			require.NoError(t, driver.Gorm(ctx, db).Exec("INSERT INTO savepoint_rows VALUES (2)").Error)
			require.Error(t, driver.Gorm(ctx, db).Exec("SELECT 1/0").Error)
			require.NoError(t, restore())

			assert.Equal(t, 1, scanOne[int](ctx, t, db, "SELECT sum(n) FROM savepoint_rows"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わったトランザクションの場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			restore, err := Savepoint(endedTx(t, db), db)

			require.ErrorIs(t, err, sql.ErrTxDone)
			assert.Nil(t, restore)
		})
	})
}

func TestTransactionTime(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じトランザクションでは、時間が経っても開始の時刻を返す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			first, err := TransactionTime(ctx, db)
			require.NoError(t, err)
			require.NoError(t, driver.Gorm(ctx, db).Exec("SELECT pg_sleep(0.01)").Error)

			second, err := TransactionTime(ctx, db)

			require.NoError(t, err)
			assert.Equal(t, first, second)
			assert.True(t, scanOne[time.Time](ctx, t, db, "SELECT clock_timestamp()").After(second))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わったトランザクションの場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := TransactionTime(endedTx(t, db), db)

			require.ErrorIs(t, err, sql.ErrTxDone)
		})
	})
}

func TestColumnNames(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の列の名前を、定義の順に返す", func(t *testing.T) {
			t.Parallel()

			got, err := ColumnNames(t.Context(), db, "realtime_stream_sequences")

			require.NoError(t, err)
			assert.Equal(t, []string{"stream_id", "last_sequence"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わったトランザクションの場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := ColumnNames(endedTx(t, db), db, "realtime_stream_sequences")

			require.ErrorIs(t, err, sql.ErrTxDone)
		})
	})
}
