package testkit

import (
	"context"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/system"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"
)

// lockTimeoutProbeHold は、待機側の lock_timeout を確実に超える保持時間です。
// waiterLockTimeout は、待機側が張る lock_timeout と statement_timeout（無効化されなければここで打ち切られる）です。
// waiterAcquireTimeout は、占有されている直列化を待つ側に掛ける取得の期限です。
const (
	lockTimeoutProbeHold = 300 * time.Millisecond
	waiterLockTimeout    = 200 * time.Millisecond
	waiterAcquireTimeout = 3 * time.Second

	advisoryLockSQL     = "SELECT pg_advisory_xact_lock($1)"
	statementTimeoutSQL = "SELECT pg_backend_pid(), setting::bigint FROM pg_settings WHERE name = 'statement_timeout'"
)

// errBeginFailed は db.Begin を、errExecFailed は Exec を、それぞれ失敗させるモックが返すエラーです。
var (
	errBeginFailed = xerrors.New("begin failed")
	errExecFailed  = xerrors.New("exec failed")
)

// unresponsiveRollbackTx は、文は成功し、ロールバックには context が終わるまで応答しないトランザクションです。
type unresponsiveRollbackTx struct {
	pgx.Tx
}

// interruptedTx は、文を実行すると、戻らずに interrupt で抜けるトランザクションです。
type interruptedTx struct {
	pgx.Tx

	interrupt func()
}

// serializationWait は、直列化を待った側の結果です。
type serializationWait struct {
	err              error
	elapsed          time.Duration
	statementTimeout int64
}

func (unresponsiveRollbackTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (unresponsiveRollbackTx) Rollback(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (i interruptedTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	i.interrupt()
	return pgconn.CommandTag{}, nil
}

func TestNewTestDB(t *testing.T) {
	t.Parallel()
	db := NewTestDB(t)
	// 返る DB が生きている（接続可能）ことを検証する。
	require.NoError(t, db.Ping(context.Background()))
}

func TestNewTestTransactionRunner(t *testing.T) {
	t.Parallel()
	runner := NewTestTransactionRunner(t)
	// 公開 API 経由で WithinTx がコールバックを実行する（実トランザクションを開始しロールバックする）ことを検証する。
	ran := false
	runner.WithinTx(func(context.Context) { ran = true })
	assert.True(t, ran)
}

func Test_testTxRunner_WithinTx(t *testing.T) {
	t.Parallel()
	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)

	testLogger := logging.NewTestLogger(t)

	db, err := driver.NewDB(dbCfg, osCfg, dbConnCfg)
	require.NoError(t, err)
	innerTxm := driver.NewTransactionManager(db, dbCfg, testLogger, system.NewSleeper())

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行時にエラーが発生しない場合、正常に終了すること", func(t *testing.T) {
			t.Parallel()
			txm := &testTxRunner{
				inner: innerTxm,
				exec:  execIn(db),
				suite: suite,
				t:     t,
			}
			txm.WithinTx(func(_ context.Context) {})
		})

		t.Run("Doがロールバックsentinel以外のnilを返す場合、NoError検証まで到達すること", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			manager := mock_tx.NewMockManager(ctrl)
			manager.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil)

			txm := &testTxRunner{
				inner: manager,
				suite: suite,
				t:     t,
			}
			txm.WithinTx(func(_ context.Context) {})
		})
	})
}

func Test_testTxRunner_WithinTxE(t *testing.T) {
	t.Parallel()
	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)
	dbConnCfg := config.NewDBConnectionConfig(cfg)

	testLogger := logging.NewTestLogger(t)

	db, err := driver.NewDB(dbCfg, osCfg, dbConnCfg)
	require.NoError(t, err)
	innerTxm := driver.NewTransactionManager(db, dbCfg, testLogger, system.NewSleeper())

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fnがnilを返す場合、トランザクションはロールバックされ検証は通ること", func(t *testing.T) {
			t.Parallel()
			txm := &testTxRunner{inner: innerTxm, exec: execIn(db), suite: suite, t: t}

			ran := false
			txm.WithinTxE(func(_ context.Context) error {
				ran = true
				return nil
			})
			assert.True(t, ran)
		})

		t.Run("fnがdeadlockを返す場合、トランザクションごと再試行されること", func(t *testing.T) {
			t.Parallel()
			txm := &testTxRunner{inner: innerTxm, exec: execIn(db), suite: suite, t: t}

			attempts := 0
			txm.WithinTxE(func(_ context.Context) error {
				attempts++
				if attempts < 2 {
					return &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
				}
				return nil
			})
			assert.Equal(t, 2, attempts)
		})
	})
}

func Test_suiteSerializer_hold(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("占有中はtxLockを保持し、解放関数を呼ぶと手放す", func(t *testing.T) {
			t.Parallel()
			requireTxLockAvailable(t, "先行するテストが txLock を解放していない")

			release, err := suite.hold(context.Background(), db)
			require.NoError(t, err)
			require.NotNil(t, release)

			assert.False(t, suite.txLock.TryLock(), "占有中に txLock を取れてしまう")

			release()
			requireTxLockAvailable(t, "解放関数を呼んでも txLock が解放されていない")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションを開始できない場合、txLockを保持したままにしない", func(t *testing.T) {
			t.Parallel()
			requireTxLockAvailable(t, "先行するテストが txLock を解放していない")

			mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
			mockDB.EXPECT().Begin(gomock.Any()).Return(nil, errBeginFailed)

			release, err := suite.hold(context.Background(), mockDB)
			require.ErrorIs(t, err, errBeginFailed)
			assert.Nil(t, release)

			requireTxLockAvailable(t, "占有に失敗したのに txLock を保持したままになっている")
		})

		t.Run("直列化の文を実行できない場合、holderを終了しtxLockを保持したままにしない", func(t *testing.T) {
			t.Parallel()
			requireTxLockAvailable(t, "先行するテストが txLock を解放していない")

			// holder は開いたまま渡す。閉じた tx を渡すと Rollback の有無が観測できず、
			// 後始末を落とす退行を見逃す。文の失敗はキャンセル済み context で決定的に起こす。
			holder, err := db.Begin(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { _ = holder.Rollback(context.Background()) })

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
			mockDB.EXPECT().Begin(gomock.Any()).Return(holder, nil)

			release, err := suite.hold(ctx, mockDB)
			require.ErrorIs(t, err, context.Canceled)
			assert.Nil(t, release)

			_, execErr := holder.Exec(context.Background(), "SELECT 1")
			require.ErrorIs(t, execErr, pgx.ErrTxClosed, "holder が終了しておらず、トランザクションが開いたまま残る")

			requireTxLockAvailable(t, "占有に失敗したのに txLock を保持したままになっている")
		})

		t.Run("advisory lockを待つ間に期限が来た場合、時間切れを返し、次の占有は待たずに同じ理由で失敗する", func(t *testing.T) {
			t.Parallel()
			HoldSuiteSerialization(t, db)

			// 開始済みの tx を渡し、期限が開始でなく advisory lock の待ちで来るようにする。
			waiter, err := db.Begin(context.Background())
			require.NoError(t, err)
			t.Cleanup(func() { _ = waiter.Rollback(context.Background()) })
			pid, _, err := readStatementTimeout(waiter.QueryRow(context.Background(), statementTimeoutSQL))
			require.NoError(t, err)
			mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
			mockDB.EXPECT().Begin(gomock.Any()).Return(waiter, nil)

			s := newSuiteSerializer(waiterAcquireTimeout, suiteReleaseTimeout)
			waited := make(chan error, 1)
			go func() {
				_, holdErr := s.hold(context.Background(), mockDB)
				waited <- holdErr
			}()
			requireAdvisoryLockWait(t, db, pid)
			require.ErrorIs(t, <-waited, errSuiteAcquireTimeout)

			// Begin の EXPECT を置かないことが、DB へ取りに行かないことの検証になる。
			release, err := s.hold(context.Background(), mock_driver.NewMockDatabaseDriver(gomock.NewController(t)))
			require.ErrorIs(t, err, errSuiteAcquireTimeout)
			assert.Nil(t, release)
		})

		t.Run("トランザクションの開始にDBが応答しない場合、期限で時間切れを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
				mockDB.EXPECT().Begin(gomock.Any()).DoAndReturn(func(ctx context.Context) (pgx.Tx, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				})
				s := newSuiteSerializer(suiteAcquireTimeout, suiteReleaseTimeout)

				startedAt := time.Now()
				release, err := s.hold(context.Background(), mockDB)
				require.ErrorIs(t, err, errSuiteAcquireTimeout)
				assert.Nil(t, release)
				assert.Equal(t, suiteAcquireTimeout, time.Since(startedAt))
				assert.True(t, s.txLock.TryLock(), "時間切れの後に txLock を保持したままになっている")
			})
		})

		t.Run("取得の途中でgoroutineが終わる場合も、holderを終了しtxLockを手放す", func(t *testing.T) {
			t.Parallel()

			requireReleasedAfterInterrupt(t, db, runtime.Goexit, func(hold func()) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					hold()
				}()
				<-done
			})
		})

		t.Run("取得の途中でpanicする場合も、holderを終了しtxLockを手放す", func(t *testing.T) {
			t.Parallel()

			requireReleasedAfterInterrupt(t, db, func() { panic("interrupted") }, func(hold func()) {
				assert.PanicsWithValue(t, "interrupted", hold)
			})
		})

		t.Run("解放のロールバックにDBが応答しない場合、呼び出し元の取り消しの後でも解放の期限まで待ち、txLockを手放す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
				mockDB.EXPECT().Begin(gomock.Any()).Return(unresponsiveRollbackTx{}, nil)
				s := newSuiteSerializer(suiteAcquireTimeout, suiteReleaseTimeout)

				ctx, cancel := context.WithCancel(context.Background())
				release, err := s.hold(ctx, mockDB)
				require.NoError(t, err)
				cancel()

				startedAt := time.Now()
				release()
				assert.Equal(t, suiteReleaseTimeout, time.Since(startedAt))
				assert.True(t, s.txLock.TryLock(), "解放の期限の後に txLock を保持したままになっている")
			})
		})
	})
}

func Test_newSuiteSerializer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得と解放の期限を取り違えずに持つ", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			assert.Equal(t, time.Minute, s.acquireTimeout)
			assert.Equal(t, time.Second, s.releaseTimeout)
		})
	})
}

func Test_suiteSerializer_lock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間切れが無ければ、txLockを取る", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			require.NoError(t, s.lock())
			assert.False(t, s.txLock.TryLock())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先の取得が時間切れなら、その理由を含むエラーを返しtxLockを手放す", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			s.timedOut = xerrors.Wrap(errSuiteAcquireTimeout, "最初の理由")

			err := s.lock()
			require.ErrorIs(t, err, errSuiteAcquireTimeout)
			require.ErrorContains(t, err, "最初の理由")
			assert.True(t, s.txLock.TryLock())
		})
	})
}

func Test_suiteSerializer_startDeadline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が来るまでは生き、来たら待った長さの分かる時間切れで打ち切る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, deadline := newSuiteSerializer(time.Minute, time.Second).startDeadline(context.Background())
				defer deadline.stop()

				time.Sleep(time.Minute - time.Nanosecond)
				synctest.Wait()
				require.NoError(t, ctx.Err())

				time.Sleep(time.Nanosecond)
				synctest.Wait()
				require.ErrorIs(t, context.Cause(ctx), errSuiteAcquireTimeout)
				require.ErrorContains(t, context.Cause(ctx), time.Minute.String())
			})
		})
	})
}

func Test_suiteSerializer_acquireError(t *testing.T) {
	t.Parallel()

	timedOutCtx, cancel := context.WithCancelCause(context.Background())
	cancel(errSuiteAcquireTimeout)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーが無ければ、期限が来ていてもnilを返し記録しない", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			require.NoError(t, s.acquireError(timedOutCtx, nil))
			require.NoError(t, s.timedOut)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が来た後のエラーは、理由を記録し、元のエラーも残して返す", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			err := s.acquireError(timedOutCtx, errExecFailed)
			require.ErrorIs(t, err, errSuiteAcquireTimeout)
			require.ErrorIs(t, err, errExecFailed)
			require.ErrorIs(t, s.timedOut, errSuiteAcquireTimeout)
			require.NotErrorIs(t, s.timedOut, errExecFailed)
		})

		t.Run("時間切れの理由そのものは、重ねずに返して記録する", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			require.EqualError(t, s.acquireError(timedOutCtx, errSuiteAcquireTimeout), errSuiteAcquireTimeout.Error())
			require.ErrorIs(t, s.timedOut, errSuiteAcquireTimeout)
		})

		t.Run("時間切れでないエラーは、そのまま返し記録しない", func(t *testing.T) {
			t.Parallel()

			s := newSuiteSerializer(time.Minute, time.Second)
			require.ErrorIs(t, s.acquireError(context.Background(), errExecFailed), errExecFailed)
			require.NoError(t, s.timedOut)
		})
	})
}

func Test_acquireDeadline_stop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限の後でも、時間切れとして打ち切らない", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, deadline := newSuiteSerializer(time.Minute, time.Second).startDeadline(context.Background())
				deadline.stop()

				time.Sleep(2 * time.Minute)
				synctest.Wait()
				assert.Equal(t, context.Canceled, context.Cause(ctx))
			})
		})
	})
}

func Test_testTxRunner_withinTx(t *testing.T) {
	t.Parallel()

	newRunner := func(t *testing.T, do func(ctx context.Context, fn func(context.Context) error) error) *testTxRunner {
		t.Helper()
		ctrl := gomock.NewController(t)
		manager := mock_tx.NewMockManager(ctrl)
		manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(do)

		return &testTxRunner{
			inner: manager,
			exec:  func(context.Context, string, ...any) error { return nil },
			suite: newSuiteSerializer(suiteAcquireTimeout, suiteReleaseTimeout), t: t,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得した後は、期限を過ぎてもfnを打ち切らない", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				runner := newRunner(t, func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) })

				ran := false
				require.NoError(t, runner.withinTx(func(ctx context.Context) error {
					time.Sleep(2 * suiteAcquireTimeout)
					synctest.Wait()
					ran = true
					return ctx.Err()
				}))
				assert.True(t, ran)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再試行のトランザクションの開始にも期限が掛かり、次は待たずに失敗する", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				runner := newRunner(t, func(ctx context.Context, fn func(context.Context) error) error {
					if err := fn(ctx); !xerrors.Is(err, errExecFailed) {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				})
				fail := func(context.Context) error {
					time.Sleep(suiteAcquireTimeout)
					return errExecFailed
				}

				startedAt := time.Now()
				require.ErrorIs(t, runner.withinTx(fail), errSuiteAcquireTimeout)
				assert.Equal(t, 2*suiteAcquireTimeout, time.Since(startedAt), "再試行の期限が、fn の終わりから数え直されていない")
				// Do の EXPECT は 1 回分なので、2 回目がトランザクションを始めれば失敗する。
				require.ErrorIs(t, runner.withinTx(fail), errSuiteAcquireTimeout)
			})
		})

		t.Run("取得と同時に期限が来た場合、fnを実行せず時間切れを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				runner := newRunner(t, func(ctx context.Context, fn func(context.Context) error) error {
					<-ctx.Done()
					return fn(ctx)
				})

				ran := false
				err := runner.withinTx(func(context.Context) error {
					ran = true
					return nil
				})
				require.ErrorIs(t, err, errSuiteAcquireTimeout)
				assert.False(t, ran)
			})
		})

		t.Run("fnのエラーは、時間切れとして扱わずそのまま返す", func(t *testing.T) {
			t.Parallel()
			runner := newRunner(t, func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) })

			require.ErrorIs(t, runner.withinTx(func(context.Context) error { return errExecFailed }), errExecFailed)
			require.NoError(t, runner.suite.timedOut)
		})
	})
}

// requireTxLockAvailable は、txLock が取得可能になるまで待ちます。
// 同居する並列テストが一時的に握るため即時とは限らず、解放漏れだけが時間切れになります。
//
// 占有の前後どちらでも呼んでください。前で呼ばないと、解放漏れが起きたとき後続が
// txLock.Lock() で止まる窓が広がります。並列サブテストの出力は親が終わるまで出ないため、
// 止まった側に巻き込まれると失敗の内容が消えます。
//
// ロックの強制解除はしません。解放漏れが再発すれば掴みに行った側は止まったままで、
// パッケージは go test のタイムアウトを待ちます。
func requireTxLockAvailable(t *testing.T, msg string) {
	t.Helper()

	require.Eventually(t, func() bool {
		if !suite.txLock.TryLock() {
			return false
		}
		suite.txLock.Unlock()
		return true
	}, 15*time.Second, 50*time.Millisecond, msg)
}

func TestHoldSuiteSerialization(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("占有中は他セッションが同じキーを取得できない", func(t *testing.T) {
			t.Parallel()
			HoldSuiteSerialization(t, db)

			// 直列化の実体は advisory lock の排他性なので、別セッション（接続プール直）から
			// 同じキーを取れないことで検証する。取れてしまうなら並行実行を止められていない。
			ctx := context.Background()
			var acquired bool
			row := db.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", txAdvisoryLockKey)
			require.NoError(t, row.Scan(&acquired))
			assert.False(t, acquired)
		})

		t.Run("占有したテストが終わると解放される", func(t *testing.T) {
			t.Parallel()

			// 解放は t.Cleanup で行われるため、占有を子テストへ閉じ込めて完了させ、
			// 親から解放後の状態を観測する。解放されないとスイート全体が止まる。
			//nolint:paralleltest // Cleanup を親の観測より先に走らせるため逐次実行する
			t.Run("占有", func(t *testing.T) {
				HoldSuiteSerialization(t, db)
			})

			ctx := context.Background()
			probe, err := db.Begin(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = probe.Rollback(ctx) })

			// 同じキーは他の並列テストの WithinTx も一時的に握るため、取得できるまで待つ。
			// 解放されないなら永久に取得できず、ここで打ち切られる。
			// probe 自身の解放漏れを避けるため、セッション単位ではなく tx 単位で取得する。
			require.Eventually(t, func() bool {
				var acquired bool
				if err := probe.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", txAdvisoryLockKey).Scan(&acquired); err != nil {
					return false
				}
				return acquired
			}, 15*time.Second, 50*time.Millisecond, "占有したテストが終わっても解放されない")
		})
	})
}

// waitForSuiteSerialization は、短い lock_timeout と statement_timeout を張ったトランザクションで直列化を取ります。
// 取りに行く直前に、自分の接続の PID を pid へ送ります。
func waitForSuiteSerialization(ctx context.Context, db driver.DatabaseDriver, pid chan<- int32) serializationWait {
	waiter, err := db.Begin(ctx)
	if err != nil {
		return serializationWait{err: err}
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), suiteReleaseTimeout)
		defer cancel()
		_ = waiter.Rollback(rollbackCtx)
	}()

	backend, _, err := readStatementTimeout(waiter.QueryRow(ctx, statementTimeoutSQL))
	if err != nil {
		return serializationWait{err: err}
	}
	for _, name := range []string{"lock_timeout", "statement_timeout"} {
		if _, err := waiter.Exec(ctx, "SELECT set_config($1, $2, true)", name, waiterLockTimeout.String()); err != nil {
			return serializationWait{err: err}
		}
	}

	pid <- backend
	startedAt := time.Now()
	if err := lockSuiteSerialization(ctx, execOf(waiter)); err != nil {
		return serializationWait{err: err}
	}
	elapsed := time.Since(startedAt)

	_, timeout, err := readStatementTimeout(waiter.QueryRow(ctx, statementTimeoutSQL))
	return serializationWait{err: err, elapsed: elapsed, statementTimeout: timeout}
}

// readStatementTimeout は、statementTimeoutSQL の行から、接続の PID と、いま効いている statement_timeout（ミリ秒）を読みます。
func readStatementTimeout(row pgx.Row) (int32, int64, error) {
	var pid int32
	var timeout int64
	err := row.Scan(&pid, &timeout)
	return pid, timeout, err
}

func Test_execIn(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)
	runner := NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxのトランザクションの中で、引数を渡して実行する", func(t *testing.T) {
			t.Parallel()

			runner.WithinTx(func(ctx context.Context) {
				require.NoError(t, execIn(db)(ctx, "SELECT set_config('testkit.exec_in', $1, true)", "set"))

				var got string
				require.NoError(t, driver.Gorm(ctx, db).Raw("SELECT current_setting('testkit.exec_in', true)").Scan(&got).Error)
				assert.Equal(t, "set", got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文が失敗した場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			var pgErr *pgconn.PgError
			require.ErrorAs(t, execIn(db)(context.Background(), "SELECT 1 / 0"), &pgErr)
			assert.Equal(t, "22012", pgErr.Code)
		})
	})
}

func Test_execOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡されたctxと引数で実行する", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(ctx, "SELECT $1", 1).Return(pgconn.CommandTag{}, nil)

			require.NoError(t, execOf(q)(ctx, "SELECT $1", 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文が失敗した場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(gomock.Any(), "SELECT 1").Return(pgconn.CommandTag{}, errExecFailed)

			require.ErrorIs(t, execOf(q)(context.Background(), "SELECT 1"), errExecFailed)
		})
	})
}

func Test_lockSuiteSerialization(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)
	runner := NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一トランザクションからの再取得は待たずに成立する", func(t *testing.T) {
			t.Parallel()
			// WithinTx が既に同じキーを保持している。advisory lock は同一トランザクション内で再入可能。
			runner.WithinTx(func(ctx context.Context) {
				require.NoError(t, lockSuiteSerialization(ctx, execIn(db)))
			})
		})

		t.Run("WithinTxのコールバックの間は、そのトランザクションが直列化のロックを保持している", func(t *testing.T) {
			t.Parallel()

			runner.WithinTx(func(ctx context.Context) {
				var held bool
				require.NoError(t, driver.Gorm(ctx, db).Raw(`SELECT EXISTS (SELECT 1 FROM pg_locks
					WHERE locktype = 'advisory' AND granted AND pid = pg_backend_pid()
					AND (classid::bigint << 32) + objid::bigint = ? AND objsubid = 1)`, txAdvisoryLockKey).Scan(&held).Error)
				assert.True(t, held)
			})
		})

		t.Run("他トランザクションが保持中でも接続のlock_timeoutとstatement_timeoutで打ち切られず、取得後はstatement_timeoutが戻る", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), suiteAcquireTimeout)
			t.Cleanup(cancel)

			// 保持側。WithinTx はこの直列化に参加するため使えず、専用の tx で握る。
			// 解放済みの tx への Rollback は ErrTxClosed を返すだけなので、後始末は無条件で行う。
			holder, err := db.Begin(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = holder.Rollback(context.Background()) })
			require.NoError(t, lockSuiteSerialization(ctx, execOf(holder)))

			waiterPID := make(chan int32, 1)
			waiterDone := make(chan serializationWait, 1)
			go func() { waiterDone <- waitForSuiteSerialization(ctx, db, waiterPID) }()

			var pid int32
			select {
			case pid = <-waiterPID:
			case got := <-waiterDone:
				require.NoError(t, got.err, "待機側がロック待ちへ入る前に失敗した")
			}

			// 待機側がロック待ちへ入る前に解放すると、lock_timeout が効いたままでも
			// 素通りして偽陽性で通る。待ちに入ったことを確認してから解放する。
			requireAdvisoryLockWait(t, db, pid)
			time.Sleep(lockTimeoutProbeHold)
			require.NoError(t, holder.Rollback(ctx))

			got := <-waiterDone
			require.NoError(t, got.err, "無効化されていなければ lock_timeout で 55P03、statement_timeout で 57014 になる")
			assert.Greater(t, got.elapsed, waiterLockTimeout, "解放を待たずに取得しており、待ち合わせを検証できていない")
			assert.Equal(t, config.NewDatabaseConfig(config.MockConfigForTest(t)).StatementTimeout().Milliseconds(),
				got.statementTimeout, "取得した後の文に、接続の既定の上限が効いていない")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得に失敗した場合、ロールバックの後の同じ接続にstatement_timeoutが戻る", func(t *testing.T) {
			t.Parallel()

			requireStatementTimeoutRestored(t, func(do func(advisoryLock func() error) error) {
				require.ErrorIs(t, do(func() error { return errExecFailed }), errExecFailed)
			})
		})

		t.Run("取得の途中でpanicした場合、ロールバックの後の同じ接続にstatement_timeoutが戻る", func(t *testing.T) {
			t.Parallel()

			requireStatementTimeoutRestored(t, func(do func(advisoryLock func() error) error) {
				assert.Panics(t, func() { _ = do(func() error { panic("interrupted") }) })
			})
		})

		t.Run("lock_timeoutの無効化に失敗した場合、advisory lockを取りに行かない", func(t *testing.T) {
			t.Parallel()

			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			// 1 文目が失敗したら 2 文目は発行しない。EXPECT を 1 つだけ置くことがその検証になる。
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL lock_timeout = 0").Return(pgconn.CommandTag{}, errExecFailed)

			require.ErrorIs(t, lockSuiteSerialization(context.Background(), execOf(q)), errExecFailed)
		})

		t.Run("statement_timeoutの無効化に失敗した場合、advisory lockを取りに行かない", func(t *testing.T) {
			t.Parallel()

			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL lock_timeout = 0").Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL statement_timeout = 0").Return(pgconn.CommandTag{}, errExecFailed)

			require.ErrorIs(t, lockSuiteSerialization(context.Background(), execOf(q)), errExecFailed)
		})

		t.Run("statement_timeoutを戻せない場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL lock_timeout = 0").Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL statement_timeout = 0").Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), advisoryLockSQL, txAdvisoryLockKey).
				Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL statement_timeout TO DEFAULT").Return(pgconn.CommandTag{}, errExecFailed)

			require.ErrorIs(t, lockSuiteSerialization(context.Background(), execOf(q)), errExecFailed)
		})

		t.Run("advisory lockの取得に失敗した場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL lock_timeout = 0").Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), "SET LOCAL statement_timeout = 0").Return(pgconn.CommandTag{}, nil)
			q.EXPECT().Exec(gomock.Any(), advisoryLockSQL, txAdvisoryLockKey).
				Return(pgconn.CommandTag{}, errExecFailed)

			require.ErrorIs(t, lockSuiteSerialization(context.Background(), execOf(q)), errExecFailed)
		})
	})
}

// requireReleasedAfterInterrupt は、hold が直列化の文の途中で interrupt により抜けても、holder のトランザクションと
// txLock が残らないことを検証します。run は、抜け方に合わせて hold を呼びます。
func requireReleasedAfterInterrupt(t *testing.T, db driver.DatabaseDriver, interrupt func(), run func(hold func())) {
	t.Helper()

	holder, err := db.Begin(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Rollback(context.Background()) })
	mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	mockDB.EXPECT().Begin(gomock.Any()).Return(interruptedTx{Tx: holder, interrupt: interrupt}, nil)
	s := newSuiteSerializer(suiteAcquireTimeout, suiteReleaseTimeout)

	run(func() { _, _ = s.hold(context.Background(), mockDB) })

	assert.True(t, s.txLock.TryLock(), "txLock を保持したままになっている")
	_, err = holder.Exec(context.Background(), "SELECT 1")
	require.ErrorIs(t, err, pgx.ErrTxClosed, "holder が終了していない")
}

// requireStatementTimeoutRestored は、直列化の取得を途中で止める run の前後で、接続の statement_timeout が
// 変わらないことを検証します。run は、advisory lock の文の代わりに advisoryLock を実行する do を受け取ります。
func requireStatementTimeoutRestored(t *testing.T, run func(do func(advisoryLock func() error) error)) {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.DBConnection.MaxConns = 1
		in.DBConnection.MinConns = 0
	})
	dbCfg := config.NewDatabaseConfig(cfg)
	db, err := driver.NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	txm := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	var interruptedPID int32
	run(func(advisoryLock func() error) error {
		return txm.Do(context.Background(), func(ctx context.Context) error {
			send := execIn(db)
			q := mock_driver.NewMockDBTX(gomock.NewController(t))
			q.EXPECT().Exec(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
					return pgconn.CommandTag{}, send(ctx, sql, args...)
				}).Times(2)
			q.EXPECT().Exec(gomock.Any(), advisoryLockSQL, txAdvisoryLockKey).
				DoAndReturn(func(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
					pid, timeout, readErr := readStatementTimeout(driver.Gorm(ctx, db).Raw(statementTimeoutSQL).Row())
					require.NoError(t, readErr)
					require.Zero(t, timeout, "待つ間の statement_timeout が無効になっていない")
					interruptedPID = pid
					return pgconn.CommandTag{}, advisoryLock()
				})
			return lockSuiteSerialization(ctx, execOf(q))
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), suiteReleaseTimeout)
	defer cancel()
	pid, timeout, err := readStatementTimeout(db.QueryRow(ctx, statementTimeoutSQL))
	require.NoError(t, err)
	assert.Equal(t, interruptedPID, pid, "別の接続を見ている")
	assert.Equal(t, dbCfg.StatementTimeout().Milliseconds(), timeout)
}

// requireAdvisoryLockWait は、pid のセッションがスイート直列化キーの advisory lock 待ちへ
// 入るまで待ちます。このキーは全パッケージが共有するため、pid で絞らないと無関係な
// セッションの待ちを自分のものと取り違えます。
func requireAdvisoryLockWait(t *testing.T, db driver.DatabaseDriver, pid int32) {
	t.Helper()

	ctx := context.Background()
	require.Eventually(t, func() bool {
		var waiting bool
		if err := db.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
				AND pid = $1 AND (classid::bigint << 32) + objid::bigint = $2 AND objsubid = 1)`,
			pid, txAdvisoryLockKey).Scan(&waiting); err != nil {
			return false
		}
		return waiting
	}, 10*time.Second, 20*time.Millisecond, "advisory lock 待ちに入らなかった")
}

func Test_getTestDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続可能なドライバを返す", func(t *testing.T) {
			t.Parallel()

			db := getTestDB(t)

			require.NotNil(t, db)
			require.NoError(t, db.Ping(context.Background()))
		})

		t.Run("複数回呼び出しても同一のドライバを共有する", func(t *testing.T) {
			t.Parallel()

			first := getTestDB(t)
			second := getTestDB(t)

			assert.Same(t, first, second)
		})
	})
}
