package cart

import (
	"context"
)

// ClearCart は、カートの行を残したまま明細をすべて取り除きます。明細の再評価は行いません
// （docs/spec/usecase/cart.md の ClearCart）。
func (u *usecase) ClearCart(ctx context.Context, subject Subject) error {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	now := u.clock.Now()
	return u.txm.Do(ctx, func(ctx context.Context) error {
		locked, found, err := u.lockCart(ctx, subject, now)
		if err != nil || !found {
			return err
		}

		locked.Clear()
		locked.Touch(now, cartTTL)
		return u.cartRepo.Update(ctx, locked)
	})
}
