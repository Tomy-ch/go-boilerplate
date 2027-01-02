package purchase

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// ErrStockNotRestorable は、キャンセルした明細ぶんを戻すと在庫の上限を超える場合のエラーです（409）。
var ErrStockNotRestorable = xerrors.Wrap(apperror.ErrConflict, "stock cannot be restored")

// detailProductIDs は、明細が参照する商品 ID を重複なく返します。
func detailProductIDs(details []purchase.PurchaseDetail) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(details))
	ids := make([]uuid.UUID, 0, len(details))
	for _, d := range details {
		if _, ok := seen[d.ProductID()]; ok {
			continue
		}
		seen[d.ProductID()] = struct{}{}
		ids = append(ids, d.ProductID())
	}

	return ids
}

// restoreStock は、キャンセルした明細ぶんの在庫を対象商品へ戻します。
// 戻すと在庫の上限を超える場合は ErrStockNotRestorable を返します。
func (u *usecase) restoreStock(ctx context.Context, details []purchase.PurchaseDetail) error {
	products, err := u.productRepo.LockByIDs(ctx, detailProductIDs(details))
	if err != nil {
		return err
	}

	if aerr := u.applyStockDelta(ctx, products, details, 1); aerr != nil {
		if xerrors.Is(aerr, product.ErrInvalidQuantity) {
			return xerrors.Wrap(ErrStockNotRestorable, aerr.Error())
		}

		return aerr
	}

	return nil
}

// applyStockDelta は、明細の数量 × sign を対象商品の在庫へ適用して永続化します。
// sign は購入時に -1、キャンセルによる復元時に 1 を取ります。products はロック済みである必要があり、
// 在庫の範囲判定は商品集約の AdjustStock が行います。
func (u *usecase) applyStockDelta(
	ctx context.Context, products product.Products, details []purchase.PurchaseDetail, sign int,
) error {
	byID := make(map[uuid.UUID]*product.Product, len(products))
	for _, p := range products {
		byID[p.ID()] = p
	}

	for _, d := range details {
		p, ok := byID[d.ProductID()]
		if !ok {
			return xerrors.Wrap(apperror.ErrNotFound, "product not found for purchase detail")
		}
		if aerr := p.AdjustStock(sign * d.Quantity()); aerr != nil {
			return aerr
		}
		if _, uerr := u.productRepo.UpdateStock(ctx, p); uerr != nil {
			return uerr
		}
	}

	return nil
}
