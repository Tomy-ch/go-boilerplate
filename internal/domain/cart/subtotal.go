package cart

import (
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// Subtotal は、snapshots に商品 ID ごとの観測値があり、購入を妨げる issue が立っていない明細を合算します。
// 各明細は観測した単価で計算し、合算の後に一度だけ丸めて決済スケールの整数へ落とします。
// 合計が決済スケールに収まらない場合は ErrSubtotalOutOfRange を返します。
func (c *Cart) Subtotal(snapshots map[uuid.UUID]ProductSnapshot) (int64, error) {
	sum := decimal.FromInt(0)

	for _, item := range c.items {
		snapshot, ok := snapshots[item.ProductID()]
		if !ok || item.Evaluate(&snapshot).BlocksPurchase() {
			continue
		}
		sum = sum.Add(snapshot.Price().Decimal().Mul(decimal.FromInt(int64(item.Quantity()))))
	}

	subtotal, err := sum.ToScaledInt64(subtotalMinorUnitDigits)
	if err != nil {
		return 0, xerrors.Join(ErrSubtotalOutOfRange, err)
	}

	return subtotal, nil
}
