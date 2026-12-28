package coupon

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
)

// InsertCoupons は、新しく発行する未使用のクーポンを 1 度にまとめて登録し、登録した枚数を返します。
// ctx がトランザクションを持つ場合は、それに参加します。
// 条件の違うクーポンを混ぜて渡せます。1 枚も無い場合は SQL を送りません。
func InsertCoupons(ctx context.Context, db driver.DatabaseDriver, coupons coupon.Coupons) (int64, error) {
	n := len(coupons)
	if n == 0 {
		return 0, nil
	}

	ids, userIDs := make([]uuid.UUID, n), make([]uuid.UUID, n)
	discountKinds, scopeKinds := make([]int16, n), make([]int16, n)
	discountValues := make([]decimal.Decimal, n)
	discountMaxAmounts, minPurchaseAmounts := make([]*int64, n), make([]*int64, n)
	scopeTargetIDs := make([]*uuid.UUID, n)
	usableFroms := make([]*time.Time, n)
	expiresAts, issuedAts := make([]time.Time, n), make([]time.Time, n)
	for i, c := range coupons {
		discountKind, err := safecast.IntToInt16(c.Discount().Kind().Code())
		if err != nil {
			return 0, err
		}
		scopeKind, err := safecast.IntToInt16(c.Scope().Kind().Code())
		if err != nil {
			return 0, err
		}

		ids[i], userIDs[i] = c.ID(), c.UserID()
		discountKinds[i], discountValues[i], discountMaxAmounts[i] = discountKind, c.Discount().Value(), c.Discount().MaxAmount()
		scopeKinds[i], scopeTargetIDs[i] = scopeKind, c.Scope().TargetID()
		minPurchaseAmounts[i], usableFroms[i] = c.MinPurchaseAmount(), c.UsableFrom()
		expiresAts[i], issuedAts[i] = c.ExpiresAt(), c.IssuedAt()
	}

	result := driver.Gorm(driver.WithQueryName(ctx, "coupon.insert_all"), db).Exec(
		insertCouponsSQL,
		ids, userIDs, discountKinds, discountValues, discountMaxAmounts, scopeKinds,
		scopeTargetIDs, minPurchaseAmounts, usableFroms, expiresAts, issuedAts,
	)
	if result.Error != nil {
		return 0, pgerror.NormalizeError(result.Error)
	}

	return result.RowsAffected, nil
}
