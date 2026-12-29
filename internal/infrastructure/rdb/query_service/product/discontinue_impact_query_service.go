package product

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/purchase"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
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

type inProgressCount struct {
	Purchases int64 `gorm:"column:purchase_count"`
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
// 実行側との対応関係は [query.DiscontinueImpactQueryService.EstimateDiscontinueImpact] を参照。
func (s *discontinueImpactService) EstimateDiscontinueImpact(
	ctx context.Context,
	productID uuid.UUID,
	now time.Time,
) (query.DiscontinueImpactReadModel, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var affected affectedCounts
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.CartItem.WithContext(driver.WithQueryName(ctx, "discontinue_impact.count_carts_and_users")).
		Select(q.CartItem.ID.Count().As("affected_cart_count"), q.User.ID.Count().As("affected_user_count")).
		Join(q.Cart, q.CartItem.CartID.EqCol(q.Cart.ID)).
		LeftJoin(q.User, q.Cart.UserID.EqCol(q.User.ID), q.User.DeletedAt.IsNull()).
		Where(q.CartItem.ProductID.Eq(productID), q.Cart.ExpiresAt.Gte(now)).
		Scan(&affected)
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

	var inProgress inProgressCount
	err = q.Purchase.WithContext(driver.WithQueryName(ctx, "discontinue_impact.count_in_progress_purchases")).
		Select(q.Purchase.ID.Distinct().Count().As("purchase_count")).
		Join(q.PurchaseDetail, q.Purchase.ID.EqCol(q.PurchaseDetail.PurchaseID)).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(q.PurchaseDetail.ProductID.Eq(productID), daoexpr.NotEqAll(q.PurchaseStatus.Code, codes)).
		Scan(&inProgress)
	if err != nil {
		return query.DiscontinueImpactReadModel{}, pgerror.NormalizeError(err)
	}

	return query.DiscontinueImpactReadModel{
		AffectedCartCount:       affected.Carts,
		AffectedUserCount:       affected.Users,
		InProgressPurchaseCount: inProgress.Purchases,
	}, nil
}
