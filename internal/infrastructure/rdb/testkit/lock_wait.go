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

// SendBackendPID は、ctx のトランザクションの接続の PID を pid へ送ります。ロックを待つ側が、待つ文の前に、
// その文と同じ ctx を渡して呼びます。
func SendBackendPID(ctx context.Context, db driver.DatabaseDriver, pid chan<- int) error {
	var v int
	if err := driver.Gorm(ctx, db).Raw("SELECT pg_backend_pid()").Scan(&v).Error; err != nil {
		return err
	}

	select {
	case pid <- v:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitUntilBlocked は、waiterPID で受け取った接続が、ctx のトランザクションのロックを待つまで待機します。
// まだ待っていない間に別の PID が届くと、次からはその接続を確かめます。
// waiterEnd は、待つ側の終了時に閉じられるチャネルです。待たずに終わった場合と、期限までに
// 待ち始めなかった場合はエラーを返します。
func WaitUntilBlocked(ctx context.Context, db driver.DatabaseDriver, waiterPID <-chan int, waiterEnd <-chan struct{}) error {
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
		if err := driver.Gorm(ctx, db).
			Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&blocked).Error; err != nil {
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
