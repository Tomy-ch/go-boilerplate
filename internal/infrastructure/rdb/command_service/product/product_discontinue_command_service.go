// Package product は、廃番のコマンドサービス（command.CommandService）の RDB 実装を提供します。
package product

import (
	"context"

	"go-boilerplate/internal/domain/coupon"
	couponcs "go-boilerplate/internal/infrastructure/rdb/command_service/coupon"
	daoquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/product/command"
	"go-boilerplate/pkg/uuid"
)

type (
	commandService struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	affectedCartRow struct {
		RecipientUserID *uuid.UUID `gorm:"column:recipient_user_id"`
		CartCount       int64      `gorm:"column:cart_count"`
	}
)

// New は、廃番のコマンドサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) command.CommandService {
	return &commandService{
		db:     db,
		tracer: tf.Infra(),
	}
}

// IssueDiscontinuationCoupons は、廃番の影響を受ける利用者へクーポンを一括発行します。
// 対象の条件と件数の意味は [command.CommandService] を参照。
//
// 分割の正当性・往復回数・行構築の契約は docs/spec/usecase/coupon.md の Command Service と
// ADR-0036 (commandservice-atomicity-criterion) の Worked instances を参照。
func (s *commandService) IssueDiscontinuationCoupons(
	ctx context.Context,
	params command.IssueDiscontinuationCouponsParams,
) (command.IssueDiscontinuationCouponsResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	var groups []affectedCartRow
	q := daoquery.Use(driver.Gorm(ctx, s.db))
	err := q.CartItem.WithContext(driver.WithQueryName(ctx, "coupon.list_discontinue_affected_carts")).
		Select(q.User.ID.As("recipient_user_id"), q.CartItem.ID.Count().As("cart_count")).
		Join(q.Cart, q.CartItem.CartID.EqCol(q.Cart.ID)).
		LeftJoin(q.User, q.Cart.UserID.EqCol(q.User.ID), q.User.DeletedAt.IsNull()).
		Where(q.CartItem.ProductID.Eq(params.ProductID), q.Cart.ExpiresAt.Gte(params.IssuedAt)).
		Group(q.User.ID).
		Scan(&groups)
	if err != nil {
		return command.IssueDiscontinuationCouponsResult{}, pgerror.NormalizeError(err)
	}

	var affectedCarts int64
	recipients := make([]uuid.UUID, 0, len(groups))
	for _, group := range groups {
		affectedCarts += group.CartCount
		if group.RecipientUserID != nil {
			recipients = append(recipients, *group.RecipientUserID)
		}
	}
	if len(recipients) == 0 {
		return command.IssueDiscontinuationCouponsResult{AffectedCartCount: affectedCarts}, nil
	}

	coupons := make(coupon.Coupons, len(recipients))
	for i, recipient := range recipients {
		id, ierr := uuid.New()
		if ierr != nil {
			return command.IssueDiscontinuationCouponsResult{}, ierr
		}

		issuedCoupon, cerr := coupon.New(id, coupon.Attributes{
			UserID:    recipient,
			Discount:  params.Discount,
			Scope:     params.Scope,
			ExpiresAt: params.ExpiresAt,
			IssuedAt:  params.IssuedAt,
		})
		if cerr != nil {
			return command.IssueDiscontinuationCouponsResult{}, cerr
		}

		coupons[i] = issuedCoupon
	}

	issued, err := couponcs.InsertCoupons(ctx, s.db, coupons)
	if err != nil {
		return command.IssueDiscontinuationCouponsResult{}, err
	}

	return command.IssueDiscontinuationCouponsResult{
		AffectedCartCount: affectedCarts,
		AffectedUserCount: int64(len(recipients)),
		IssuedCouponCount: issued,
	}, nil
}
