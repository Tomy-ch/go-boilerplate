package testkit

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lockWaitTestTimeout = time.Minute

func openTx(ctx context.Context, t *testing.T, db driver.DatabaseDriver) (context.Context, func()) {
	t.Helper()

	txm := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
	)
	opened, release, ended := make(chan context.Context, 1), make(chan struct{}), make(chan struct{})
	var err error
	go func() {
		defer close(ended)
		err = txm.Do(ctx, func(txCtx context.Context) error {
			opened <- txCtx
			<-release

			return errRollbackForTest
		})
	}()
	rollback := sync.OnceFunc(func() {
		close(release)
		<-ended
	})
	t.Cleanup(rollback)

	var txCtx context.Context
	select {
	case txCtx = <-opened:
	case <-ended:
		require.NoError(t, err)
	}

	return txCtx, rollback
}

func backendPID(ctx context.Context, t *testing.T, db driver.DatabaseDriver) int {
	t.Helper()

	var pid int
	require.NoError(t, driver.Gorm(ctx, db).Raw("SELECT pg_backend_pid()").Scan(&pid).Error)

	return pid
}

// contendAdvisoryLock は、holder に key のロックを取らせ、start が閉じるか holder の ctx が終わると、waiter に同じロックを取らせます。
// 返すチャネルは waiter が待ち終えると閉じます。後始末では holder をロールバックし、
// waiter が待ち終えるまで待ちます。
func contendAdvisoryLock(
	holder, waiter context.Context, t *testing.T, db driver.DatabaseDriver, rollbackHolder func(), key int64, start <-chan struct{},
) <-chan struct{} {
	t.Helper()

	require.NoError(t, driver.Gorm(holder, db).Exec("SELECT pg_advisory_xact_lock($1)", key).Error)

	waiterEnd := make(chan struct{})
	go func() {
		defer close(waiterEnd)
		select {
		case <-start:
		case <-holder.Done():
		}
		_ = driver.Gorm(waiter, db).Exec("SELECT pg_advisory_xact_lock($1)", key).Error
	}()
	t.Cleanup(func() {
		rollbackHolder()
		<-waiterEnd
	})

	return waiterEnd
}

func closedChan() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)

	return ch
}

// openPolledTx は、開いたままのトランザクションを専用の DB に作ります。
// 準備の文を送り終えてから arm を呼ぶと、その後の文が終わるたびに、何番目の文かを onQuery に渡します。
func openPolledTx(
	ctx context.Context, t *testing.T, onQuery func(n int64),
) (driver.DatabaseDriver, context.Context, func(), func()) {
	t.Helper()

	var armed atomic.Bool
	var queries atomic.Int64
	db := NewObservedTestDB(t, func(ObservedQuery) {
		if armed.Load() {
			onQuery(queries.Add(1))
		}
	})
	txCtx, rollback := openTx(ctx, t, db)

	return db, txCtx, rollback, func() { armed.Store(true) }
}

func TestSendBackendPID(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したトランザクションの接続のPIDを送る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			target, _ := openTx(ctx, t, db)

			pid := make(chan int, 1)
			require.NoError(t, SendBackendPID(target, db, pid))

			require.Len(t, pid, 1)
			assert.Equal(t, backendPID(target, t, db), <-pid)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PIDの照会に失敗した場合、そのエラーを返して何も送らない", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			target, rollback := openTx(ctx, t, db)
			rollback()

			pid := make(chan int, 1)
			require.ErrorIs(t, SendBackendPID(context.WithoutCancel(target), db, pid), sql.ErrTxDone)
			assert.Empty(t, pid)
		})

		t.Run("照会の後、受け取られないまま取り消された場合、待ち続けずに取り消しを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			const settle = 100 * time.Millisecond
			pid, returned := make(chan int), make(chan struct{})
			t.Cleanup(func() { close(returned) })
			observed := NewObservedTestDB(t, func(ObservedQuery) {
				time.AfterFunc(settle, cancel)
				go func() {
					select {
					case <-time.After(lockWaitDeadline):
					case <-returned:
						return
					}
					select {
					case <-pid:
					case <-returned:
					}
				}()
			})

			require.ErrorIs(t, SendBackendPID(ctx, observed, pid), context.Canceled)
		})
	})
}

func TestWaitUntilBlocked(t *testing.T) {
	t.Parallel()

	const (
		blockedKey    = 8_246_914
		thirdPartyKey = 8_246_915
		switchedKey   = 8_246_916
	)

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相手がこのトランザクションのロックを待ち始めたら戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			polled := make(chan struct{})
			holderDB, holder, rollbackHolder, arm := openPolledTx(ctx, t, func(n int64) {
				if n == 1 {
					close(polled)
				}
			})
			waiter, _ := openTx(ctx, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(waiter, t, db)
			waiterEnd := contendAdvisoryLock(holder, waiter, t, db, rollbackHolder, blockedKey, polled)

			arm()

			require.NoError(t, WaitUntilBlocked(holder, holderDB, waiterPID, waiterEnd))
		})

		t.Run("後から別のPIDが届いた場合、そのPIDのロック待ちを確かめて戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			waiter, _ := openTx(ctx, t, db)
			idle, _ := openTx(ctx, t, db)
			replacementPID := backendPID(waiter, t, db)
			waiterPID := make(chan int, 2)
			waiterPID <- backendPID(idle, t, db)
			var polls atomic.Int64
			holderDB, holder, rollbackHolder, arm := openPolledTx(ctx, t, func(n int64) {
				polls.Store(n)
				if n == 1 {
					waiterPID <- replacementPID
				}
			})
			waiterEnd := contendAdvisoryLock(holder, waiter, t, db, rollbackHolder, switchedKey, closedChan())
			arm()

			require.NoError(t, WaitUntilBlocked(holder, holderDB, waiterPID, waiterEnd))
			assert.GreaterOrEqual(t, polls.Load(), int64(2), "後から届いた PID を照会していない")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相手がPIDを送らずに終わった場合、errWaiterNotBlockedを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			waiterEnd := make(chan struct{})
			close(waiterEnd)

			err := WaitUntilBlocked(ctx, db, make(chan int), waiterEnd)
			require.ErrorIs(t, err, errWaiterNotBlocked)
		})

		t.Run("相手がロックを待たずに終わった場合、errWaiterNotBlockedを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			waiter, _ := openTx(ctx, t, db)
			pid := backendPID(waiter, t, db)
			waiterPID := make(chan int)
			waiterEnd := make(chan struct{})
			go func() {
				defer close(waiterEnd)
				select {
				case waiterPID <- pid:
				case <-ctx.Done():
				}
			}()

			err := WaitUntilBlocked(ctx, db, waiterPID, waiterEnd)
			require.ErrorIs(t, err, errWaiterNotBlocked)
		})

		t.Run("相手が別のトランザクションのロックを待っている場合、待ったと見なさず期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			blocker, rollbackBlocker := openTx(ctx, t, db)
			waiter, _ := openTx(ctx, t, db)
			unrelated, _ := openTx(ctx, t, db)
			pid := backendPID(waiter, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- pid
			waiterEnd := contendAdvisoryLock(blocker, waiter, t, db, rollbackBlocker, thirdPartyKey, closedChan())
			require.NoError(t, WaitUntilBlocked(blocker, db, waiterPID, waiterEnd))

			waitCtx, waitCancel := context.WithTimeout(unrelated, time.Second)
			defer waitCancel()
			waiterPID <- pid
			err := WaitUntilBlocked(waitCtx, db, waiterPID, waiterEnd)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("PIDが届かないまま期限を過ぎた場合、期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()

			err := WaitUntilBlocked(ctx, db, make(chan int), make(chan struct{}))
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("呼び出し側に期限が無く、PIDも届かない場合、自分の期限で期限切れを返す", func(t *testing.T) {
			t.Parallel()
			waiterEnd := make(chan struct{})
			rescue := time.AfterFunc(3*lockWaitDeadline, func() { close(waiterEnd) })
			defer rescue.Stop()

			err := WaitUntilBlocked(context.Background(), db, make(chan int), waiterEnd)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("ロック待ちの照会に失敗した場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			holder, rollback := openTx(ctx, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(holder, t, db)
			rollback()

			err := WaitUntilBlocked(context.WithoutCancel(holder), db, waiterPID, make(chan struct{}))
			require.ErrorIs(t, err, sql.ErrTxDone)
		})
	})
}
