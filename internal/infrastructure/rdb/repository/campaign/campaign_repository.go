// Package campaign は、キャンペーンリポジトリ（campaign.Repository）の RDB 実装を提供します。
package campaign

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/campaign"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、campaign.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) campaign.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// Create は、定義済みの集約をそのまま 1 行へ写します。コードが既に使われている場合は
// 一意制約違反が正規化された結果を返します。
func (r *repository) Create(ctx context.Context, c *campaign.Campaign) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	totalLimit, err := safecast.IntToInt32(c.TotalLimit())
	if err != nil {
		return err
	}
	perUserLimit, err := safecast.IntToInt32(c.PerUserLimit())
	if err != nil {
		return err
	}
	issuedCount, err := safecast.IntToInt32(c.IssuedCount())
	if err != nil {
		return err
	}

	t := c.Template()
	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.create")).
		Omit(q.Campaign.SuspendedAt, q.Campaign.CreatedAt, q.Campaign.UpdatedAt).
		Create(&model.Campaign{
			ID:                      c.ID(),
			Code:                    c.Code().Value(),
			DiscountKind:            t.DiscountKindName(),
			DiscountValue:           t.DiscountValue(),
			DiscountMaxAmount:       t.DiscountMaxAmount(),
			ScopeKind:               t.ScopeKindName(),
			ScopeTargetID:           t.ScopeTargetID(),
			CouponMinPurchaseAmount: t.MinPurchaseAmount(),
			CouponUsableFrom:        t.UsableFrom(),
			CouponExpiresAt:         t.ExpiresAt(),
			StartsAt:                c.StartsAt(),
			EndsAt:                  c.EndsAt(),
			TotalLimit:              totalLimit,
			PerUserLimit:            perUserLimit,
			IssuedCount:             issuedCount,
		}))
}

// FindList は、配布期間の開始が新しい順で取得します。
func (r *repository) FindList(ctx context.Context, params campaign.ListParams) (campaign.Campaigns, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkPage(ctx, params); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.find_list")).
		Order(q.Campaign.StartsAt.Desc(), q.Campaign.ID.Desc()).
		Limit(int(params.Limit)).
		Offset(int(params.Offset)).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	cs := make(campaign.Campaigns, len(rows))
	for i, row := range rows {
		c, cerr := rowToCampaign(row)
		if cerr != nil {
			return nil, cerr
		}
		cs[i] = c
	}

	return cs, nil
}

func checkPage(ctx context.Context, params campaign.ListParams) error {
	if params.Limit >= 0 && params.Offset >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit and offset must not be negative")
}

// CountAll は、キャンペーンの総件数を返します。
func (r *repository) CountAll(ctx context.Context) (int, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	total, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.count_all")).Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return int(total), nil
}

// LockByCode は、正規化済みコードで行ロックを取り、集約を再構築します。
func (r *repository) LockByCode(ctx context.Context, code campaign.Code) (*campaign.Campaign, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.lock_by_code")).
		Where(q.Campaign.Code.Eq(code.Value())).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToCampaign(row)
}

// LockByID は、ID で行ロックを取り、集約を再構築します。
func (r *repository) LockByID(ctx context.Context, id uuid.UUID) (*campaign.Campaign, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.lock_by_id")).
		Where(q.Campaign.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToCampaign(row)
}

// CountClaims は、指定利用者がそのキャンペーンから既に受け取った枚数を返します。
func (r *repository) CountClaims(ctx context.Context, params campaign.ClaimCountParams) (int, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	count, err := q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "campaign.count_claims")).
		Where(q.CampaignClaim.CampaignID.Eq(params.CampaignID), q.CampaignClaim.UserID.Eq(params.UserID)).
		Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	return int(count), nil
}

// RecordClaim は、発行済み枚数の加算と受け取り記録の挿入を 1 つのトランザクションの中で行います。
// 加算は issued_count < total_limit を条件とし、0 行を ErrIssuedConcurrently へ写します。
// 0 行を NotFound へ正規化しない理由は docs/spec/domain/campaign.md の Repository Methods > RecordClaim を参照。
func (r *repository) RecordClaim(ctx context.Context, claim *campaign.Claim) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.increment_issued_count")).
		Where(q.Campaign.ID.Eq(claim.CampaignID()), q.Campaign.IssuedCount.LtCol(q.Campaign.TotalLimit)).
		UpdateSimple(q.Campaign.IssuedCount.Add(1), q.Campaign.UpdatedAt.SetCol(field.NewTime("", "").Now()))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		return campaign.ErrIssuedConcurrently
	}

	return pgerror.NormalizeError(q.CampaignClaim.WithContext(driver.WithQueryName(ctx, "campaign.create_claim")).
		Omit(q.CampaignClaim.CreatedAt, q.CampaignClaim.UpdatedAt).
		Create(&model.CampaignClaim{
			ID:         claim.ID(),
			CampaignID: claim.CampaignID(),
			UserID:     claim.UserID(),
			CouponID:   claim.CouponID(),
			ClaimedAt:  claim.ClaimedAt(),
		}))
}

// UpdateSuspended は、suspended_at IS NULL を条件に更新し、0 行を ErrAlreadySuspended へ写します。
func (r *repository) UpdateSuspended(ctx context.Context, id uuid.UUID, suspendedAt time.Time) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, err := q.Campaign.WithContext(driver.WithQueryName(ctx, "campaign.update_suspended")).
		Where(q.Campaign.ID.Eq(id), q.Campaign.SuspendedAt.IsNull()).
		UpdateSimple(q.Campaign.SuspendedAt.Value(suspendedAt), q.Campaign.UpdatedAt.SetCol(field.NewTime("", "").Now()))
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		return campaign.ErrAlreadySuspended
	}

	return nil
}

// rowToCampaign は、永続化された行からキャンペーンを再構築します。
func rowToCampaign(row *model.Campaign) (*campaign.Campaign, error) {
	code, err := campaign.NewCode(row.Code)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	template, err := campaign.NewTemplate(campaign.TemplateAttributes{
		DiscountKindName:  row.DiscountKind,
		DiscountValue:     row.DiscountValue,
		DiscountMaxAmount: row.DiscountMaxAmount,
		ScopeKindName:     row.ScopeKind,
		ScopeTargetID:     row.ScopeTargetID,
		MinPurchaseAmount: row.CouponMinPurchaseAmount,
		UsableFrom:        row.CouponUsableFrom,
		ExpiresAt:         row.CouponExpiresAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	c, err := campaign.Reconstruct(row.ID, campaign.Attributes{
		Code:         code,
		Template:     template,
		StartsAt:     row.StartsAt,
		EndsAt:       row.EndsAt,
		TotalLimit:   int(row.TotalLimit),
		PerUserLimit: int(row.PerUserLimit),
	}, int(row.IssuedCount), row.SuspendedAt)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	return c, nil
}
