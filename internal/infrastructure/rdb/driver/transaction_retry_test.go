package driver_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	sqldriver "database/sql/driver"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	"go-boilerplate/pkg/xerrors"
)

func Test_txManager_Do(t *testing.T) {
	t.Parallel()

	// 接続の取得で生 SQLSTATE を注入し、tx を mock せずにリトライ挙動を検証する。
	retryablePgErr := &pgconn.PgError{Code: "40001"}    // serialization_failure
	nonRetryablePgErr := &pgconn.PgError{Code: "23505"} // unique_violation

	// 実 DB を共有する非モック系ケース用のマネージャ。
	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)

	db, err := driver.NewDB(dbCfg, osCfg, dbConnCfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	manager := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションがコミットされる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			err := manager.Do(ctx, func(_ context.Context) error {
				return nil
			})
			require.NoError(t, err)
		})

		t.Run("すでにtxがある場合", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			tx, err := conn.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tx.Rollback()) })
			var outer, inner, after string
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text").Scan(&outer))

			err = manager.Do(driver.WithTx(ctx, tx), func(ctx context.Context) error {
				got, ok := driver.TxFromContext(ctx)
				require.True(t, ok)
				return got.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text").Scan(&inner)
			})

			require.NoError(t, err)
			assert.Equal(t, outer, inner)
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text").Scan(&after))
			assert.Equal(t, outer, after)
		})

		t.Run("1回目のリトライ可能エラー後に2回目の試行でコミットが成功する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
			dbCfg := config.NewDatabaseConfig(cfg)
			dbConnCfg := config.NewDBConnectionConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			realDB, err := driver.NewDB(dbCfg, osCfg, dbConnCfg)
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, realDB.Close())
			})

			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(1)
			m := driver.NewTransactionManager(realDB, dbCfg, logging.NewTestLogger(t), sleeper)

			attempts := 0
			err = m.Do(context.Background(), func(_ context.Context) error {
				attempts++
				if attempts == 1 {
					return retryablePgErr
				}
				return nil
			})

			require.NoError(t, err)
			assert.Equal(t, 2, attempts)
		})

		t.Run("COMMIT が serialization_failure を返したら2回目で確定し、書いた行は1回分だけ残る", func(t *testing.T) {
			t.Parallel()

			assertCommitConflictWritesOnce(t, db)
		})

		t.Run("接続が 1 本でも、入れ子の Do は外側の tx を使い、接続を待っていた別の要求も成功する", nestedOnSingleConnection)
		t.Run("書いた後の文が serialization_failure なら、やり直した 1 回分だけが残る", writesOnceAfterConflict)
		t.Run("入れ子の中で競合したら、内側だけをやり直さず、外側の tx 全体をやり直す", nestedConflictRetriesOuter)
		t.Run("実際のデッドロックで取り消された側だけが tx 全体をやり直し、両方が確定する", deadlockVictimRetries)
		t.Run("使っている間に接続を切られても、次の要求は新しい接続で成功する", nextRequestAfterTermination)
		t.Run("試行のたびに取り出した *gorm.DB には、前の試行の条件が残らない", conditionsDoNotAccumulate)
		t.Run("fn が文の途中の panic を回収して nil を返すと、panic の前に書いた行が確定する", recoveredPanicCommits)
		t.Run("引数か受け取った値を変換できなくても、同じ tx で続けて読み書きできる", continuesAfterConversionError)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再試行の前の試行の tx には戻れず、その書き込みは残らない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(1)
			m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)
			schema, err := txpoc.NewSchemaName(rand.Reader)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), db, schema)) })
			require.NoError(t, txpoc.CreateIsolatedSchema(context.Background(), db, schema, nil))
			table := pgx.Identifier{schema, "writes"}.Sanitize()
			_, err = db.Exec(context.Background(), "CREATE TABLE "+table+" (attempt int)")
			require.NoError(t, err)

			var (
				oldDB *gorm.DB
				oldTx *sql.Tx
				xids  []string
			)
			err = m.Do(context.Background(), func(ctx context.Context) error {
				var xid string
				require.NoError(t, driver.Gorm(ctx, db).Raw("SELECT pg_current_xact_id()::text").Scan(&xid).Error)
				xids = append(xids, xid)
				require.NoError(t, driver.Gorm(ctx, db).Exec("INSERT INTO "+table+" VALUES ($1)", len(xids)).Error)
				if len(xids) == 1 {
					var ok bool
					oldDB = driver.Gorm(ctx, db)
					oldTx, ok = driver.TxFromContext(ctx)
					require.True(t, ok)
					return retryablePgErr
				}

				require.ErrorIs(t, oldDB.WithContext(ctx).Exec("SELECT 1").Error, sql.ErrTxDone)
				_, err := oldTx.ExecContext(ctx, "SELECT 1")
				require.ErrorIs(t, err, sql.ErrTxDone)
				return nil
			})

			require.NoError(t, err)
			require.Len(t, xids, 2)
			var first, second string
			require.NoError(t, db.QueryRow(context.Background(),
				"SELECT pg_xact_status($1::text::xid8), pg_xact_status($2::text::xid8)", xids[0], xids[1]).Scan(&first, &second))
			assert.Equal(t, "aborted", first)
			assert.Equal(t, "committed", second)
			rows, err := db.Query(context.Background(), "SELECT attempt FROM "+table)
			require.NoError(t, err)
			written, err := pgx.CollectRows(rows, pgx.RowTo[int])
			require.NoError(t, err)
			assert.Equal(t, []int{2}, written)
		})

		t.Run("COMMIT が deadlock_detected を返し続けたら、上限まで再試行して ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.TxMaxRetries = 2
			}))
			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(1)
			m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)

			attempts := 0
			err := m.Do(context.Background(), func(ctx context.Context) error {
				attempts++
				require.NoError(t, driver.FailCommitWith(ctx, db, "40P01"))
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, 2, attempts)
		})

		t.Run("COMMIT の前の競合と COMMIT の競合を、同じ上限で数える", func(t *testing.T) {
			t.Parallel()

			assertConflictsShareLimit(t, db)
		})

		t.Run("上限が1なら、COMMIT の競合を再試行しない", func(t *testing.T) {
			t.Parallel()

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.TxMaxRetries = 1
			}))
			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)
			m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)

			attempts := 0
			err := m.Do(context.Background(), func(ctx context.Context) error {
				attempts++
				require.NoError(t, driver.FailCommitWith(ctx, db, "40001"))
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, 1, attempts)
		})

		t.Run("COMMIT が競合以外のエラーを返したら、再試行せず結果不明を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)
			m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)

			attempts := 0
			err := m.Do(context.Background(), func(ctx context.Context) error {
				attempts++
				require.NoError(t, driver.FailCommitWith(ctx, db, "23505"))
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			require.NotErrorIs(t, err, apperror.ErrConflict)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "23505", pgErr.Code)
			assert.Equal(t, 1, attempts)
		})

		t.Run("トランザクションがロールバックされる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			err := manager.Do(ctx, func(_ context.Context) error {
				return xerrors.New("rollback")
			})
			require.Error(t, err)
			require.EqualError(t, err, "rollback")
		})

		t.Run("パニックが発生した場合にロールバックされる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			defer func() {
				r := recover()
				assert.NotNil(t, r)
			}()

			_ = manager.Do(ctx, func(_ context.Context) error {
				panic("panic occurred")
			})
		})

		t.Run("serialization_failureが続くとmaxAttemptsまで再試行しErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
			maxAttempts := dbCfg.TxMaxRetries()
			mockDB.EXPECT().Conn(gomock.Any()).Return(nil, retryablePgErr).Times(maxAttempts)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(maxAttempts - 1)

			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			err := m.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("リトライ不可エラーは1回で返し待機しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			mockDB.EXPECT().Conn(gomock.Any()).Return(nil, nonRetryablePgErr).Times(1)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			err := m.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("リトライ待機中にcontextがキャンセルされると直前のエラーを正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			mockDB.EXPECT().Conn(gomock.Any()).Return(nil, retryablePgErr).Times(1)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(context.Canceled).Times(1)

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			err := m.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("接続の取得がcontext.DeadlineExceededを返すとErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			mockDB.EXPECT().Conn(gomock.Any()).Return(nil, context.DeadlineExceeded).Times(1)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			err := m.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("借りた直後に閉じていた接続では、fnを動かさず再試行せずにErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			conn, err := db.Conn(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			require.NoError(t, conn.Raw(func(dc any) error {
				c, ok := dc.(*stdlib.Conn)
				if !ok {
					return xerrors.New("not a pgx connection")
				}
				return c.Conn().Close(context.Background())
			}))
			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			mockDB.EXPECT().Conn(gomock.Any()).Return(conn, nil).Times(1)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)

			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			called := false
			err = m.Do(context.Background(), func(context.Context) error {
				called = true
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, sqldriver.ErrBadConn)
			require.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.False(t, called)
		})

		t.Run("接続の取得がcontext.Canceledを返すとErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
			mockDB.EXPECT().Conn(gomock.Any()).Return(nil, context.Canceled).Times(1)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Times(0)

			dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
			m := driver.NewTransactionManager(mockDB, dbCfg, logging.NewTestLogger(t), sleeper)
			err := m.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("fnが成功してもcommitが失敗するとそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			err := manager.Do(ctx, func(txCtx context.Context) error {
				_ = driver.Gorm(txCtx, db).Exec("SELECT 1/0").Error
				return nil
			})
			require.ErrorIs(t, err, pgx.ErrTxCommitRollback)
		})

		t.Run("rollback失敗時はエラーログを出力し元のエラーを返す", func(t *testing.T) {
			t.Parallel()

			// fn が tx を先に閉じてロールバック不能にした状態を使う。
			observedLogger, logs := logging.NewObservedTestLogger(t)
			m := driver.NewTransactionManager(db, dbCfg, observedLogger, system.NewSleeper())

			fnErr := xerrors.New("fn failed after closing tx")
			err := m.Do(context.Background(), func(txCtx context.Context) error {
				tx, ok := driver.TxFromContext(txCtx)
				require.True(t, ok)
				require.NoError(t, tx.Rollback())
				return fnErr
			})

			require.ErrorIs(t, err, fnErr)
			assert.Equal(t, 1, logs.FilterMessage("Failed to rollback transaction").Len())
		})

		t.Run("fnがruntime.Goexitで中断しても接続がリークしない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
			dbCfg := config.NewDatabaseConfig(cfg)
			dbConnCfg := config.NewDBConnectionConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			goexitDB, err := driver.NewDB(dbCfg, osCfg, dbConnCfg)
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, goexitDB.Close())
			})

			m := driver.NewTransactionManager(goexitDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

			// runtime.Goexit で testify の FailNow と同じ中断を再現する。
			before := goexitDB.Stats().AcquiredConns()

			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = m.Do(context.Background(), func(_ context.Context) error {
					runtime.Goexit()
					return nil
				})
			}()
			<-done

			require.Eventually(t, func() bool {
				return goexitDB.Stats().AcquiredConns() <= before
			}, 2*time.Second, 10*time.Millisecond)
		})

		t.Run("接続を待つ間に要求が取り消されたら、待つのをやめて ErrCanceled を返し、fn を動かさない", canceledWhileWaitingForConnection)
		t.Run("終わった tx の中で得たものを使っても、文を送らず ErrTxDone を返す", handlesAfterEnd)
		t.Run("fn の文が毎回 serialization_failure なら、設定した上限で止める", retriesUpToLimit)
		t.Run("再試行を待つ間に取り消されたら、次の試行をせず元の失敗を返す", canceledWhileBackingOff)
		t.Run("fn の文が lock_not_available なら、再試行せず ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "55P03", apperror.ErrUnavailable)
		})
		t.Run("fn の文が query_canceled なら、再試行せず ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "57014", apperror.ErrUnavailable)
		})
		t.Run("fn の文が unique_violation なら、再試行せず ErrConflict を返す", func(t *testing.T) {
			t.Parallel()
			requireNotRetried(t, "23505", apperror.ErrConflict)
		})
		t.Run("失敗した文のエラーを fn が捨てても、続く文を断り、成功にせず、書いた行を残さない", swallowedFailure)
		t.Run("文の引数の変換で panic しても、書いた行を残さず、接続を返す", func(t *testing.T) {
			t.Parallel()
			requireRolledBackAfterInterrupt(t, func() { panic("boom") }, "boom")
		})
		t.Run("文の引数の変換で runtime.Goexit しても、書いた行を残さず、接続を返す", func(t *testing.T) {
			t.Parallel()
			requireRolledBackAfterInterrupt(t, runtime.Goexit, nil)
		})
		t.Run("結果を読む途中で接続を切られたら、読めた行だけで成功にせず、接続を返す", func(t *testing.T) {
			t.Parallel()
			requireFailedWhileReading(t, "pg_terminate_backend(pg_backend_pid())::text", "57P01")
		})
		t.Run("結果を読む途中で文が失敗したら、読めた行だけで成功にせず、接続を返す", func(t *testing.T) {
			t.Parallel()
			requireFailedWhileReading(t, "(1 / (g - 2))::text", "22012")
		})
		t.Run("書いた後に要求が取り消されたら、fn が nil を返しても COMMIT を送らず、行を残さない", func(t *testing.T) {
			t.Parallel()
			requireNotCommittedAfterRequestEnd(t, context.Canceled, apperror.ErrCanceled)
		})
		t.Run("書いた後に要求の期限が切れたら、fn が nil を返しても COMMIT を送らず、行を残さない", func(t *testing.T) {
			t.Parallel()
			requireNotCommittedAfterRequestEnd(t, context.DeadlineExceeded, apperror.ErrUnavailable)
		})
		t.Run("実行中の文は、要求が取り消されるとサーバーでも止まる", runningStatementCanceled)
		t.Run("COMMIT が届く前にサーバーが接続を終わらせたら、再試行せず結果不明を返す", terminatedBeforeCommit)
		t.Run("ROLLBACK が届かなければ、期限で fn のエラーを返し、接続を切って tx とロックを終わらせる", rollbackNeverArrives)
		t.Run("切れた接続に続けて送った文は、サーバーへ送られず、別の接続でもやり直されない", statementAfterBadConn)
	})
}

func assertCommitConflictWritesOnce(t *testing.T, db driver.DatabaseDriver) {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	ctrl := gomock.NewController(t)
	sleeper := mock_clock.NewMockSleeper(ctrl)
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)
	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), db, schema)) })
	require.NoError(t, txpoc.CreateIsolatedSchema(context.Background(), db, schema, nil))
	table := pgx.Identifier{schema, "writes"}.Sanitize()
	_, err = db.Exec(context.Background(), "CREATE TABLE "+table+" (attempt int)")
	require.NoError(t, err)

	attempts := 0
	err = m.Do(context.Background(), func(ctx context.Context) error {
		attempts++
		if err := driver.Gorm(ctx, db).Exec("INSERT INTO "+table+" VALUES ($1)", attempts).Error; err != nil {
			return err
		}
		if attempts == 1 {
			require.NoError(t, driver.FailCommitWith(ctx, db, "40001"))
		}
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
	rows, err := db.Query(context.Background(), "SELECT attempt FROM "+table)
	require.NoError(t, err)
	written, err := pgx.CollectRows(rows, pgx.RowTo[int])
	require.NoError(t, err)
	assert.Equal(t, []int{2}, written)
}

func assertConflictsShareLimit(t *testing.T, db driver.DatabaseDriver) {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) {
		in.Database.TxMaxRetries = 3
	}))
	ctrl := gomock.NewController(t)
	sleeper := mock_clock.NewMockSleeper(ctrl)
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), sleeper)

	attempts := 0
	err := m.Do(context.Background(), func(ctx context.Context) error {
		attempts++
		if attempts == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		require.NoError(t, driver.FailCommitWith(ctx, db, "40001"))
		return nil
	})

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Equal(t, 3, attempts)
}
