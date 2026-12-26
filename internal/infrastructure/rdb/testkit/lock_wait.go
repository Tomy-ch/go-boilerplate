package testkit

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/xerrors"
)

const (
	lockWaitDeadline     = 10 * time.Second
	lockWaitPollInterval = 10 * time.Millisecond
)

var errWaiterNotBlocked = xerrors.New("waiter was not blocked by holder tx")

// SendBackendPID は、db の接続の PID を pid へ送ります。ロックを待つ側が、待つ文の前に、
// その文と同じトランザクションの db を渡して呼びます。
func SendBackendPID(ctx context.Context, db driver.DBTX, pid chan<- int) error {
	var v int
	if err := db.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&v); err != nil {
		return err
	}

	select {
	case pid <- v:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitUntilBlocked は、waiterPID で受け取った接続が、db のトランザクションのロックを待つまで待機します。
// waiterEnd は、待つ側の終了時に閉じられるチャネルです。待たずに終わった場合と、期限までに
// 待ち始めなかった場合はエラーを返します。
func WaitUntilBlocked(ctx context.Context, db driver.DBTX, waiterPID <-chan int, waiterEnd <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, lockWaitDeadline)
	defer cancel()

	var pid int
	select {
	case pid = <-waiterPID:
	case <-waiterEnd:
		return errWaiterNotBlocked
	case <-ctx.Done():
		return ctx.Err()
	}

	for {
		var blocked bool
		if err := db.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return nil
		}

		select {
		case pid = <-waiterPID:
		case <-waiterEnd:
			return errWaiterNotBlocked
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockWaitPollInterval):
		}
	}
}
