package txpoc

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/driver"
)

type bridgedKey struct{}

// Bridged は、fn に渡す ctx へ、Do がその試行で借りた接続の橋渡しを載せます。
// 橋渡しは、fn が戻った時に終わります。入れ子の Do では、外側の橋渡しを使い続けます。
func Bridged(fn func(ctx context.Context) error) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		borrowed, ok := ctx.Value(connKey{}).(txConn)
		if !ok {
			return errNoBorrowedConn
		}
		if ctx.Value(bridgedKey{}) == borrowed.conn {
			return fn(ctx)
		}
		b := driver.NewBridge(borrowed.conn, borrowed.cancel)
		defer b.End()
		return fn(driver.WithBridge(context.WithValue(ctx, bridgedKey{}, borrowed.conn), b))
	}
}

// CancelBorrowed は、ctx の試行の tx を外から取り消します。橋渡しが取り消さずに止まった試験を、終わらせるために使います。
func CancelBorrowed(ctx context.Context) {
	if borrowed, ok := ctx.Value(connKey{}).(txConn); ok {
		borrowed.cancel()
	}
}
