package product

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/query"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
)

type discontinueImpactService struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

type affectedCounts struct {
	Carts int64 `gorm:"column:affected_cart_count"`
	Users int64 `gorm:"column:affected_user_count"`
}

// NewDiscontinueImpactQueryService は、廃番の影響見積もりクエリサービスの RDB 実装を生成して返します。
func NewDiscontinueImpactQueryService(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.DiscontinueImpactQueryService {
	return &discontinueImpactService{
		db:     db,
		tracer: tf.Infra(),
	}
}

// EstimateDiscontinueImpact は、商品を廃番にした場合の影響を件数で取得します。
// 進行中の購入は母集団が異なるため、カートと受給者とは別の問い合わせで数えます。実行側との対応関係は
// [query.DiscontinueImpactQueryService.EstimateDiscontinueImpact] を参照。
func (s *discontinueImpactService) EstimateDiscontinueImpact(
	ctx context.Context,
	productID uuid.UUID,
	now time.Time,
) (query.DiscontinueImpactReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var affected affectedCounts
	err := driver.Gorm(driver.WithQueryName(ctx, "discontinue_impact.count_carts_and_users"), s.db).
		Raw(countImpactCartsAndUsersSQL, productID, now).
		Take(&affected).Error
	if err != nil {
		return query.DiscontinueImpactReadModel{}, pgerror.NormalizeError(err)
	}

	// 「進行中」の定義は購入集約が持つため、終端の code をドメインから受け取って渡します。
	terminal := purchase.TerminalStatusCodes()
	codes := make([]int16, len(terminal))
	for i, c := range terminal {
		converted, cerr := safecast.IntToInt16(c)
		if cerr != nil {
			return query.DiscontinueImpactReadModel{}, cerr
		}
		codes[i] = converted
	}

	var purchases int64
	err = driver.Gorm(driver.WithQueryName(ctx, "discontinue_impact.count_in_progress_purchases"), s.db).
		Raw(countImpactInProgressPurchasesSQL, productID, codes).
		Take(&purchases).Error
	if err != nil {
		return query.DiscontinueImpactReadModel{}, pgerror.NormalizeError(err)
	}

	return query.DiscontinueImpactReadModel{
		AffectedCartCount:       affected.Carts,
		AffectedUserCount:       affected.Users,
		InProgressPurchaseCount: purchases,
	}, nil
}
