package user

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gen"
	"gorm.io/gorm/clause"
)

// PurgeByIDs は、指定した ID の論理削除済みユーザーを従属データごと物理削除し、削除したユーザーの件数を返します。
// 論理削除されていないユーザーは従属データも残るため、返る件数が ids の件数を下回ることがあります。
// 複数の文で消すため、呼び出し側のトランザクションの中で呼びます。外で呼ぶと、途中で失敗したときに従属データだけが失われます。
func (r *repository) PurgeByIDs(ctx context.Context, ids []uuid.UUID) (int64, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if len(ids) == 0 {
		return 0, nil
	}

	if err := r.purgeDependents(ctx, ids); err != nil {
		return 0, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.User.WithContext(driver.WithQueryName(ctx, "user.purge")).
		Where(daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()).
		Delete()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return result.RowsAffected, nil
}

// 受け取り記録はクーポンを参照するため、クーポンより先に消します。
// 論理削除済みに限る条件は、ユーザーの削除とそろえます。ずれると、残るユーザーの従属行だけが失われます。
func (r *repository) purgeDependents(ctx context.Context, ids []uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, r.db))
	if _, err := q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "user.purge_campaign_claims")).
		Where(gen.Exists(q.User.WithContext(ctx).
			Select(q.User.ID).
			Where(q.User.ID.EqCol(q.CampaignClaim.UserID), daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()))).
		Delete(); err != nil {
		return pgerror.NormalizeError(err)
	}
	if _, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "user.purge_coupons")).
		Where(gen.Exists(q.User.WithContext(ctx).
			Select(q.User.ID).
			Where(q.User.ID.EqCol(q.Coupon.UserID), daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()))).
		Delete(); err != nil {
		return pgerror.NormalizeError(err)
	}
	if _, err := r.purgeCarts(ctx, ids); err != nil {
		return err
	}
	if _, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user.purge_identities")).
		Where(gen.Exists(q.User.WithContext(ctx).
			Select(q.User.ID).
			Where(q.User.ID.EqCol(q.UserIdentity.UserID), daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()))).
		Delete(); err != nil {
		return pgerror.NormalizeError(err)
	}
	if _, err := q.UserRole.WithContext(driver.WithQueryName(ctx, "user.purge_roles")).
		Where(gen.Exists(q.User.WithContext(ctx).
			Select(q.User.ID).
			Where(q.User.ID.EqCol(q.UserRole.UserID), daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()))).
		Delete(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// purgeCarts は、カートを ID の順にロックしてから消し、消した件数を返します（ADR-0036）。ユーザーの行はロックしません。
func (r *repository) purgeCarts(ctx context.Context, ids []uuid.UUID) (int64, error) {
	q := query.Use(driver.Gorm(ctx, r.db))
	c := q.Cart.As("c")
	result, err := q.Cart.WithContext(driver.WithQueryName(ctx, "user.purge_carts")).
		Where(q.Cart.Columns(q.Cart.ID).In(c.WithContext(ctx).
			Select(c.ID).
			Join(q.User, c.UserID.EqCol(q.User.ID)).
			Where(daoexpr.EqAny(q.User.ID, ids), q.User.DeletedAt.IsNotNull()).
			Order(c.ID).
			Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "c"}}))).
		Delete()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return result.RowsAffected, nil
}
