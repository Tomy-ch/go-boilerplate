package testkit

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lockWaitTestTimeout = time.Minute

// queryHook は、QueryRow を実行するたびに afterQuery を呼ぶ DBTX です。
type queryHook struct {
	driver.DBTX

	afterQuery func()
}

func (q queryHook) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := q.DBTX.QueryRow(ctx, sql, args...)
	q.afterQuery()

	return row
}

func beginForLockWait(ctx context.Context, t *testing.T, db driver.DatabaseDriver) pgx.Tx {
	t.Helper()

	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWaitTestTimeout)
		defer cancel()
		_ = tx.Rollback(cleanupCtx)
	})

	return tx
}

func backendPID(ctx context.Context, t *testing.T, db driver.DBTX) int {
	t.Helper()

	var pid int
	require.NoError(t, db.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))

	return pid
}

// contendAdvisoryLock は、holder に key のロックを取らせ、waiter に同じロックを待たせます。
// 返すチャネルは waiter が待ち終えると閉じます。後始末では holder をロールバックし、
// waiter が待ち終えるまで待ちます。
func contendAdvisoryLock(ctx context.Context, t *testing.T, holder, waiter pgx.Tx, key int64) <-chan struct{} {
	t.Helper()

	_, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key)
	require.NoError(t, err)

	waiterEnd := make(chan struct{})
	go func() {
		defer close(waiterEnd)
		_, _ = waiter.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key)
	}()
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWaitTestTimeout)
		defer cancel()
		_ = holder.Rollback(cleanupCtx)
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
			target := beginForLockWait(ctx, t, db)

			pid := make(chan int, 1)
			require.NoError(t, SendBackendPID(ctx, target, pid))

			require.Len(t, pid, 1)
			assert.Equal(t, backendPID(ctx, t, target), <-pid)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PIDの照会に失敗した場合、そのエラーを返して何も送らない", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			closed := beginForLockWait(ctx, t, db)
			require.NoError(t, closed.Rollback(ctx))

			pid := make(chan int, 1)
			require.ErrorIs(t, SendBackendPID(ctx, closed, pid), pgx.ErrTxClosed)
			assert.Empty(t, pid)
		})

		t.Run("受け取られないまま期限を過ぎた場合、待ち続けずに期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			err := SendBackendPID(ctx, driver.New(ctx, db), make(chan int))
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
			holder, waiter := beginForLockWait(ctx, t, db), beginForLockWait(ctx, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(ctx, t, waiter)
			waiterEnd := contendAdvisoryLock(ctx, t, holder, waiter, blockedKey)

			require.NoError(t, WaitUntilBlocked(ctx, holder, waiterPID, waiterEnd))
		})

		t.Run("後から別のPIDが届いた場合、そのPIDのロック待ちを確かめて戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			holder, waiter := beginForLockWait(ctx, t, db), beginForLockWait(ctx, t, db)
			idle := beginForLockWait(ctx, t, db)
			replacementPID := backendPID(ctx, t, waiter)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(ctx, t, idle)
			waiterEnd := contendAdvisoryLock(ctx, t, holder, waiter, switchedKey)
			observed := queryHook{DBTX: holder, afterQuery: sync.OnceFunc(func() { waiterPID <- replacementPID })}

			require.NoError(t, WaitUntilBlocked(ctx, observed, waiterPID, waiterEnd))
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

			err := WaitUntilBlocked(ctx, driver.New(ctx, db), make(chan int), waiterEnd)
			require.ErrorIs(t, err, errWaiterNotBlocked)
		})

		t.Run("相手がロックを待たずに終わった場合、errWaiterNotBlockedを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			pid := backendPID(ctx, t, beginForLockWait(ctx, t, db))
			waiterPID := make(chan int)
			waiterEnd := make(chan struct{})
			go func() {
				defer close(waiterEnd)
				select {
				case waiterPID <- pid:
				case <-ctx.Done():
				}
			}()

			err := WaitUntilBlocked(ctx, driver.New(ctx, db), waiterPID, waiterEnd)
			require.ErrorIs(t, err, errWaiterNotBlocked)
		})

		t.Run("相手が別のトランザクションのロックを待っている場合、待ったと見なさず期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			blocker, waiter := beginForLockWait(ctx, t, db), beginForLockWait(ctx, t, db)
			unrelated := beginForLockWait(ctx, t, db)
			pid := backendPID(ctx, t, waiter)
			waiterPID := make(chan int, 1)
			waiterPID <- pid
			waiterEnd := contendAdvisoryLock(ctx, t, blocker, waiter, thirdPartyKey)
			require.NoError(t, WaitUntilBlocked(ctx, blocker, waiterPID, waiterEnd))

			waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
			defer waitCancel()
			waiterPID <- pid
			err := WaitUntilBlocked(waitCtx, unrelated, waiterPID, waiterEnd)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("PIDが届かないまま期限を過ぎた場合、期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()

			err := WaitUntilBlocked(ctx, driver.New(ctx, db), make(chan int), make(chan struct{}))
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("ロック待ちの照会に失敗した場合、そのエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			closed := beginForLockWait(ctx, t, db)
			waiterPID := make(chan int, 1)
			waiterPID <- backendPID(ctx, t, closed)
			require.NoError(t, closed.Rollback(ctx))

			err := WaitUntilBlocked(ctx, closed, waiterPID, make(chan struct{}))
			require.ErrorIs(t, err, pgx.ErrTxClosed)
		})
	})
}
