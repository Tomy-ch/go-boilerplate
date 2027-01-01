// Package coupon は、販促クーポン一括発行のコマンドサービス（command.CommandService）の RDB 実装を
// 提供します。
package coupon

import (
	"context"

	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/coupon/command"
	"go-boilerplate/pkg/uuid"
)

type (
	commandService struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	recipientRow struct {
		ID uuid.UUID `gorm:"column:id"`
	}
)

// New は、販促クーポン一括発行のコマンドサービスの RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) command.CommandService {
	return &commandService{
		db:     db,
		tracer: tf.Infra(),
	}
}

// IssuePromotionalCoupons は、退会していないすべての利用者へクーポンを一括発行します。
//
// 分割の正当性・往復回数・行構築の契約は docs/spec/usecase/coupon.md の Command Service と
// ADR-0037 (predicate-defined-set-writes-on-commandservice) を参照。
func (s *commandService) IssuePromotionalCoupons(
	ctx context.Context,
	params command.IssuePromotionalCouponsParams,
) (command.IssuePromotionalCouponsResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, s.db))
	var recipients []recipientRow
	err := q.User.WithContext(driver.WithQueryName(ctx, "coupon.find_bulk_issue_recipients")).
		Select(q.User.ID).
		Where(q.User.DeletedAt.IsNull()).
		Scan(&recipients)
	if err != nil {
		return command.IssuePromotionalCouponsResult{}, pgerror.NormalizeError(err)
	}
	if len(recipients) == 0 {
		return command.IssuePromotionalCouponsResult{}, nil
	}

	coupons := make(coupon.Coupons, len(recipients))
	for i, recipient := range recipients {
		id, ierr := uuid.New()
		if ierr != nil {
			return command.IssuePromotionalCouponsResult{}, ierr
		}

		issuedCoupon, cerr := coupon.New(id, coupon.Attributes{
			UserID:    recipient.ID,
			Discount:  params.Discount,
			Scope:     params.Scope,
			ExpiresAt: params.ExpiresAt,
			IssuedAt:  params.IssuedAt,
		})
		if cerr != nil {
			return command.IssuePromotionalCouponsResult{}, cerr
		}
		coupons[i] = issuedCoupon
	}

	issued, err := InsertCoupons(ctx, s.db, coupons)
	if err != nil {
		return command.IssuePromotionalCouponsResult{}, err
	}

	return command.IssuePromotionalCouponsResult{
		RecipientCount:    int64(len(recipients)),
		IssuedCouponCount: issued,
	}, nil
}
