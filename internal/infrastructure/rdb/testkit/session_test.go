package testkit

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func scanOne[T any](ctx context.Context, t *testing.T, db driver.DatabaseDriver, query string) T {
	t.Helper()

	var v T
	require.NoError(t, driver.Gorm(ctx, db).Raw(query).Scan(&v).Error)

	return v
}

func assertPgCode(t *testing.T, err error, code string) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, code, pgErr.Code)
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
				if err := SetLocal(ctx, observed, LocalSetting{Name: "search_path", Value: "pg_catalog"}); err != nil {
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

			err := SetLocal(ctx, db, LocalSetting{Name: "lock_timeout", Value: "not-a-duration"})

			assertPgCode(t, err, "22023")
		})

		t.Run("トランザクションの外の場合、何も変えずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := SetLocal(t.Context(), db, LocalSetting{Name: "lock_timeout", Value: "1s"})

			require.ErrorIs(t, err, errOutsideTransaction)
		})
	})
}

func TestTruncateCascade(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)
	createTables := func(ctx context.Context, t *testing.T) {
		t.Helper()
		require.NoError(t, driver.Gorm(ctx, db).Exec(
			`CREATE TEMP TABLE "Truncate ""Parent""" (id int PRIMARY KEY) ON COMMIT DROP;
			CREATE TEMP TABLE truncate_child (parent_id int REFERENCES "Truncate ""Parent""" (id)) ON COMMIT DROP;
			INSERT INTO "Truncate ""Parent""" VALUES (1);
			INSERT INTO truncate_child VALUES (1)`,
		).Error)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用が要る名前の表と、それを参照する表を空にする", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			createTables(ctx, t)

			require.NoError(t, TruncateCascade(ctx, db, `Truncate "Parent"`))

			assert.Zero(t, scanOne[int](ctx, t, db, `SELECT count(*) FROM "Truncate ""Parent"""`))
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

			assertPgCode(t, err, "42P01")
			require.NoError(t, restore())
			assert.Equal(t, 1, scanOne[int](ctx, t, db, "SELECT count(*) FROM truncate_child"))
		})

		t.Run("トランザクションの外の場合、表を空にせずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			var queries atomic.Int64
			observed := NewObservedTestDB(t, func(ObservedQuery) { queries.Add(1) })

			err := TruncateCascade(t.Context(), observed, "no_such_table_for_testkit")

			require.ErrorIs(t, err, errOutsideTransaction)
			assert.Zero(t, queries.Load(), "断る前に文を送っている")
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

		t.Run("地点を2つ作っても、先に作った関数は先の地点まで戻す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			require.NoError(t, driver.Gorm(ctx, db).Exec("CREATE TEMP TABLE savepoint_rows (n int) ON COMMIT DROP").Error)
			restoreFirst, err := Savepoint(ctx, db)
			require.NoError(t, err)
			require.NoError(t, driver.Gorm(ctx, db).Exec("INSERT INTO savepoint_rows VALUES (1)").Error)
			_, err = Savepoint(ctx, db)
			require.NoError(t, err)

			require.NoError(t, restoreFirst())

			assert.Zero(t, scanOne[int](ctx, t, db, "SELECT count(*) FROM savepoint_rows"))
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

		t.Run("地点を作った後にトランザクションが終わった場合、戻す関数がエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, rollback := openTx(t.Context(), t, db)
			restore, err := Savepoint(context.WithoutCancel(ctx), db)
			require.NoError(t, err)
			rollback()

			require.ErrorIs(t, restore(), sql.ErrTxDone)
		})

		t.Run("トランザクションの外の場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := Savepoint(t.Context(), db)

			require.ErrorIs(t, err, errOutsideTransaction)
		})
	})
}

func TestTransactionTime(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間が経っても、同じトランザクションの既定値 now() が入れる時刻を返す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			require.NoError(t, driver.Gorm(ctx, db).Exec(
				"CREATE TEMP TABLE default_times (at timestamptz DEFAULT now()) ON COMMIT DROP; SELECT pg_sleep(0.01)",
			).Error)

			got, err := TransactionTime(ctx, db)

			require.NoError(t, err)
			require.NoError(t, driver.Gorm(ctx, db).Exec("INSERT INTO default_times DEFAULT VALUES").Error)
			assert.Equal(t, scanOne[time.Time](ctx, t, db, "SELECT at FROM default_times"), got)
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

		t.Run("同じ名前の表が複数ある場合、文が使う表の、残っている列を定義の順に返す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)
			require.NoError(t, driver.Gorm(ctx, db).Exec(
				`CREATE TEMP TABLE outbox (b int, dropped int, c int, "A" int) ON COMMIT DROP;
				ALTER TABLE pg_temp.outbox DROP COLUMN dropped`,
			).Error)

			got, err := ColumnNames(ctx, db, "outbox")

			require.NoError(t, err)
			assert.Equal(t, []string{"b", "c", "A"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無い場合、空の一覧ではなくエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := ColumnNames(t.Context(), db, "no_such_table_for_testkit")

			assertPgCode(t, err, "42P01")
		})
	})
}

func TestTryKeyShareLock(t *testing.T) {
	t.Parallel()

	const table = `Key "Share"?`
	quoted := clause.Expr{SQL: `"Key ""Share""?"`}
	// NOWAIT が外れても固まらないように期限を付ける。lock_timeout のエラーは NOWAIT と同じコードなので、先に切れないようにする。
	const deadline = 5 * time.Second
	db := NewIsolatedSchema(t).Open(t, logging.NewTestLogger(t), func(StatementRecord) {},
		func(l *config.Loader) { l.Database.LockTimeout = 2 * deadline })
	require.NoError(t, driver.Gorm(t.Context(), db).Exec(`CREATE TABLE "Key ""Share""?" (id uuid PRIMARY KEY)`).Error)
	insertRow := func(t *testing.T) uuid.UUID {
		t.Helper()
		id, err := uuid.New()
		require.NoError(t, err)
		require.NoError(t, driver.Gorm(t.Context(), db).Exec("INSERT INTO ? VALUES (?)", quoted, id).Error)

		return id
	}
	hold := func(t *testing.T, strength string, id uuid.UUID) context.Context {
		t.Helper()
		ctx, _ := openTx(t.Context(), t, db)
		require.NoError(t, driver.Gorm(ctx, db).Exec("SELECT id FROM ? WHERE id = ? "+strength, quoted, id).Error)

		return ctx
	}
	try := func(t *testing.T, table string, id uuid.UUID) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		defer cancel()

		return TryKeyShareLock(ctx, db, table, id)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符と ? を含む名前の表でも、ほかの行だけがロックされていれば、対象の行のロックを取れる", func(t *testing.T) {
			t.Parallel()

			target, other := insertRow(t), insertRow(t)
			hold(t, "FOR UPDATE", other)

			require.NoError(t, try(t, table, target))
		})

		t.Run("FOR NO KEY UPDATE でロックされた行のロックは取れる", func(t *testing.T) {
			t.Parallel()

			id := insertRow(t)
			hold(t, "FOR NO KEY UPDATE", id)

			require.NoError(t, try(t, table, id))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("FOR UPDATE でロックされた行の場合、待たずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			id := insertRow(t)
			hold(t, "FOR UPDATE", id)

			assertPgCode(t, try(t, table, id), "55P03")
		})

		t.Run("行が無い場合、取れたことにせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			missing, err := uuid.New()
			require.NoError(t, err)

			require.ErrorIs(t, try(t, table, missing), gorm.ErrRecordNotFound)
		})

		t.Run("表の名前に続けて書いた文は、名前の一部として扱う", func(t *testing.T) {
			t.Parallel()

			assertPgCode(t, try(t, `Key "Share"? --`, insertRow(t)), "42P01")
		})

		t.Run("ロックを持つトランザクションのctxの場合、取れたことにせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			id := insertRow(t)
			ctx := hold(t, "FOR UPDATE", id)

			require.ErrorIs(t, TryKeyShareLock(ctx, db, table, id), errInsideTransaction)
		})

		t.Run("終わったトランザクションのctxの場合、別の接続で試さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, TryKeyShareLock(endedTx(t, db), db, table, insertRow(t)), errInsideTransaction)
		})
	})
}

func Test_transaction(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxのトランザクションで文を送るDBを返す", func(t *testing.T) {
			t.Parallel()

			ctx, _ := openTx(t.Context(), t, db)

			got, err := transaction(ctx, db)

			require.NoError(t, err)
			var pid int
			require.NoError(t, got.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
			assert.Equal(t, backendPID(ctx, t, db), pid)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxにトランザクションが無い場合、エラーを返す", func(t *testing.T) {
			t.Parallel()

			got, err := transaction(t.Context(), db)

			require.ErrorIs(t, err, errOutsideTransaction)
			assert.Nil(t, got)
		})
	})
}
