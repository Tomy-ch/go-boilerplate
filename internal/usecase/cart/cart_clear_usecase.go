package cart

import (
	"context"
)

// ClearCart は、再評価を行いません。応答は本文を持たず価格を 1 つも提示していないため、
// 提示価格を記録すると、次の取得で立つはずの priceIncreased を消してしまいます
// （docs/spec/usecase/cart.md の ClearCart）。
//
// カートの行は消しません。消すと直後の操作でセッショントークンが発行し直され、利用者の
// 同一性が切れます。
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
