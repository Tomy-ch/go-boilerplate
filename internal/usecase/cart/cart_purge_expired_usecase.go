package cart

import (
	"context"
)

// DefaultPurgeBatchSize は、PurgeExpired の 1 バッチあたり削除件数の既定値です。
const DefaultPurgeBatchSize int32 = 1_000

// PurgeExpired は、有効期限を過ぎたカートを削除します（docs/spec/usecase/cart.md の PurgeExpired）。
func (u *usecase) PurgeExpired(ctx context.Context, batchSize int32) (int, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if batchSize <= 0 {
		batchSize = DefaultPurgeBatchSize
	}
	now := u.clock.Now()

	var total int
	for {
		deleted, err := u.cartRepo.DeleteExpired(ctx, now, batchSize)
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted < int(batchSize) {
			return total, nil
		}
	}
}
