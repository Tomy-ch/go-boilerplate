package cart

import (
	"context"
)

// RemoveItem は、指定した商品の明細を取り除きます。明細の再評価は行いません
// （docs/spec/usecase/cart.md の RemoveItem）。商品 ID が nil の場合は、該当する明細が無いものとして扱います。
func (u *usecase) RemoveItem(ctx context.Context, params RemoveItemParams) error {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if params.ProductID.IsNil() {
		return nil
	}

	now := u.clock.Now()
	return u.txm.Do(ctx, func(ctx context.Context) error {
		locked, found, err := u.lockCart(ctx, params.Subject, now)
		if err != nil || !found {
			return err
		}
		if rerr := locked.RemoveItem(params.ProductID); rerr != nil {
			return rerr
		}

		locked.Touch(now, cartTTL)
		return u.cartRepo.Update(ctx, locked)
	})
}
