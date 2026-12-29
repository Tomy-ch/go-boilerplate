package coupon

import (
	"context"

	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/safecast"
)

// InsertCoupons は、新しく発行する未使用のクーポンを 1 度にまとめて登録し、登録した枚数を返します。
// ctx がトランザクションを持つ場合は、それに参加します。
// 条件の違うクーポンを混ぜて渡せます。1 枚も無い場合は SQL を送りません。
func InsertCoupons(ctx context.Context, db driver.DatabaseDriver, coupons coupon.Coupons) (int64, error) {
	if len(coupons) == 0 {
		return 0, nil
	}

	rows := make([]*model.Coupon, len(coupons))
	for i, c := range coupons {
		discountKind, err := safecast.IntToInt16(c.Discount().Kind().Code())
		if err != nil {
			return 0, err
		}
		scopeKind, err := safecast.IntToInt16(c.Scope().Kind().Code())
		if err != nil {
			return 0, err
		}

		rows[i] = &model.Coupon{
			ID:                c.ID(),
			UserID:            c.UserID(),
			DiscountKind:      discountKind,
			DiscountValue:     c.Discount().Value(),
			DiscountMaxAmount: c.Discount().MaxAmount(),
			ScopeKind:         scopeKind,
			ScopeTargetID:     c.Scope().TargetID(),
			MinPurchaseAmount: c.MinPurchaseAmount(),
			UsableFrom:        c.UsableFrom(),
			ExpiresAt:         c.ExpiresAt(),
			IssuedAt:          c.IssuedAt(),
		}
	}

	q := query.Use(driver.Gorm(ctx, db))
	err := q.Coupon.WithContext(driver.WithQueryName(ctx, "coupon.insert_all")).
		Clauses(daoexpr.InsertByColumn()).
		Omit(q.Coupon.UsedAt, q.Coupon.CreatedAt, q.Coupon.UpdatedAt).
		Create(rows...)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return int64(len(coupons)), nil
}
