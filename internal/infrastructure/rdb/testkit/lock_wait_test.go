package testkit

import (
	"context"
	"database/sql"
	"sync"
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

// openTx は、開いたままのトランザクションの ctx と、それをロールバックして終わりを待つ関数を返します。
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

// contendAdvisoryLock は、holder に key のロックを取らせ、waiter に同じロックを待たせます。
// 返すチャネルは waiter が待ち終えると閉じます。後始末では holder をロールバックし、
// waiter が待ち終えるまで待ちます。
func contendAdvisoryLock(
	holder, waiter context.Context, t *testing.T, db driver.DatabaseDriver, rollbackHolder func(), key int64,
) <-chan struct{} {
	t.Helper()

	require.NoError(t, driver.Gorm(holder, db).Exec("SELECT pg_advisory_xact_lock($1)", key).Error)

	waiterEnd := make(chan struct{})
	go func() {
		defer close(waiterEnd)
		_ = driver.Gorm(waiter, db).Exec("SELECT pg_advisory_xact_lock($1)", key).Error
	}()
	t.Cleanup(func() {
		rollbackHolder()
		<-waiterEnd
	})

	return waiterEnd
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

		t.Run("受け取られないまま期限を過ぎた場合、待ち続けずに期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			err := SendBackendPID(ctx, db, make(chan int))
			require.ErrorIs(t, err, context.DeadlineExceeded)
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
			holder, rollbackHolder := openTx(ctx, t, db)
			waiter, _ := openTx(ctx, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(waiter, t, db)
			waiterEnd := contendAdvisoryLock(holder, waiter, t, db, rollbackHolder, blockedKey)

			require.NoError(t, WaitUntilBlocked(holder, db, waiterPID, waiterEnd))
		})

		t.Run("後から別のPIDが届いた場合、そのPIDのロック待ちを確かめて戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			holder, rollbackHolder := openTx(ctx, t, db)
			waiter, _ := openTx(ctx, t, db)
			idle, _ := openTx(ctx, t, db)
			idlePID, replacementPID := backendPID(idle, t, db), backendPID(waiter, t, db)
			waiterEnd := contendAdvisoryLock(holder, waiter, t, db, rollbackHolder, switchedKey)
			waiterPID := make(chan int)
			go func() {
				for _, pid := range []int{idlePID, replacementPID} {
					select {
					case waiterPID <- pid:
					case <-ctx.Done():
						return
					}
				}
			}()

			require.NoError(t, WaitUntilBlocked(holder, db, waiterPID, waiterEnd))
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
			waiterEnd := contendAdvisoryLock(blocker, waiter, t, db, rollbackBlocker, thirdPartyKey)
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
