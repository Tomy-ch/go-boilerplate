package testkit

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lockWaitTestTimeout = time.Minute

func TestSendBackendPID(t *testing.T) {
	t.Parallel()

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したトランザクションの接続のPIDを送る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			target, err := db.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = target.Rollback(context.WithoutCancel(ctx)) }()

			pid := make(chan int, 1)
			require.NoError(t, SendBackendPID(ctx, target, pid))

			var expected int
			require.NoError(t, target.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&expected))
			assert.Equal(t, expected, <-pid)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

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

	const contendedKey = 8_246_914

	db := NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相手がこのトランザクションのロックを待ち始めたら戻る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			holder, err := db.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
			waiter, err := db.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = waiter.Rollback(context.WithoutCancel(ctx)) }()

			_, err = holder.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", contendedKey)
			require.NoError(t, err)

			waiterPID := make(chan int, 1)
			require.NoError(t, SendBackendPID(ctx, waiter, waiterPID))
			waiterEnd := make(chan struct{})
			var waiterErr error
			go func() {
				defer close(waiterEnd)
				_, waiterErr = waiter.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", contendedKey)
			}()

			waitErr := WaitUntilBlocked(ctx, holder, waiterPID, waiterEnd)
			rollbackErr := holder.Rollback(ctx)
			<-waiterEnd

			require.NoError(t, waitErr)
			require.NoError(t, rollbackErr)
			require.NoError(t, waiterErr)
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
			waiter, err := db.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = waiter.Rollback(context.WithoutCancel(ctx)) }()

			waiterPID := make(chan int)
			waiterEnd := make(chan struct{})
			sendErr := make(chan error, 1)
			go func() {
				defer close(waiterEnd)
				sendErr <- SendBackendPID(ctx, waiter, waiterPID)
			}()

			err = WaitUntilBlocked(ctx, driver.New(ctx, db), waiterPID, waiterEnd)
			require.ErrorIs(t, err, errWaiterNotBlocked)
			require.NoError(t, <-sendErr)
		})

		t.Run("相手がロックを待たないまま期限を過ぎた場合、期限切れを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), lockWaitTestTimeout)
			defer cancel()
			waiter, err := db.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = waiter.Rollback(context.WithoutCancel(ctx)) }()
			waiterPID := make(chan int, 1)
			require.NoError(t, SendBackendPID(ctx, waiter, waiterPID))

			waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
			defer waitCancel()
			err = WaitUntilBlocked(waitCtx, driver.New(waitCtx, db), waiterPID, make(chan struct{}))
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}
