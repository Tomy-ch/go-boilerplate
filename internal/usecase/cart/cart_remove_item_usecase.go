package cart

import (
	"context"
)

// RemoveItem は、再評価を行いません。応答は本文を持たず価格を 1 つも提示していないため、
// 提示価格を記録すると、次の取得で立つはずの priceIncreased を消してしまいます
// （docs/spec/usecase/cart.md の RemoveItem）。
//
// nil の商品 ID は、カートへ届く前に「該当する明細が無い」として扱います。カート内の明細が
// nil の商品 ID を持つことは構造上あり得ないため、これは削除の冪等の一部です。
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
