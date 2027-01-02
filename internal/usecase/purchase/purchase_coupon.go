package purchase

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// restoreCoupon は、キャンセルした購入が適用していたクーポンを未使用へ戻します。
// クーポンを適用していない購入では何もしません。失効したクーポンは戻さず、それは失敗ではありません
// （規則は docs/spec/usecase/purchase.md の § クーポンの返却（CancelPurchase））。
func (u *usecase) restoreCoupon(ctx context.Context, couponID *uuid.UUID, now time.Time) error {
	if couponID == nil {
		return nil
	}

	c, err := u.couponRepo.LockByID(ctx, *couponID)
	if err != nil {
		return err
	}

	restored, rerr := c.Restore(now)
	if rerr != nil {
		return rerr
	}
	if !restored {
		return nil
	}

	return u.couponRepo.UpdateUnused(ctx, c.ID())
}

// redeemRequestedCoupon は、要求にクーポンの指定があればそれを引き換えます。指定が無ければ nil を返します。
func (u *usecase) redeemRequestedCoupon(
	ctx context.Context, params CreatePurchaseParams, now time.Time,
) (*coupon.Coupon, error) {
	if params.CouponID == nil {
		return nil, nil //nolint:nilnil // 「クーポンの指定が無い」を表す正当な状態で、エラーではない
	}

	return u.redeemCoupon(ctx, *params.CouponID, params.UserID, now)
}

// markCouponUsed は、引き換えたクーポンを使用済みとして確定させます。購入行を書いたあとに呼びます
// （順序の理由は docs/spec/usecase/purchase.md の § クーポンの適用（CreatePurchase）を参照）。
func (u *usecase) markCouponUsed(ctx context.Context, redeemed *coupon.Coupon, now time.Time) error {
	if redeemed == nil {
		return nil
	}

	return u.couponRepo.UpdateUsed(ctx, redeemed.ID(), now)
}

// redeemCoupon は、指定されたクーポンを行ロックのもとで検証し、使用済みへ遷移させます。
// エラーの畳み方は docs/spec/usecase/purchase.md の § クーポンの適用（CreatePurchase）を参照。
func (u *usecase) redeemCoupon(
	ctx context.Context, couponID, userID uuid.UUID, now time.Time,
) (*coupon.Coupon, error) {
	c, err := u.couponRepo.LockByID(ctx, couponID)
	if err != nil {
		if xerrors.Is(err, apperror.ErrNotFound) {
			return nil, notHeldError()
		}
		return nil, err
	}
	if !c.IsHeldBy(userID) {
		return nil, notHeldError()
	}

	if rerr := c.Redeem(now); rerr != nil {
		return nil, apperror.WithDetails(rerr, coupon.FieldCouponID)
	}

	return c, nil
}

// notHeldError は、保有していないクーポンを指した場合のエラーを組み立てます。
func notHeldError() error {
	return apperror.WithDetails(coupon.ErrNotHeld, coupon.FieldCouponID)
}
