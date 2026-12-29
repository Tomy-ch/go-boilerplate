// Package purchase は、購入リポジトリ（purchase.Repository）の RDB 実装を提供します。
package purchase

import (
	"context"
	"slices"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

const (
	purchaseNotFoundMessage = "purchase not found"

	// 1 つの文の引数（明細の件数 × 書く列の数）は、PostgreSQL の上限の 65,535 個までです。
	detailInsertBatchSize = 1000
)

type (
	repository struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	joinedPurchase struct {
		model.Purchase

		StatusCode int16 `gorm:"column:status_code"`
	}

	joinedPurchaseDetail struct {
		model.Purchase

		StatusCode int16  `gorm:"column:status_code"`
		StatusName string `gorm:"column:status_name"`
	}
)

// New は、purchase.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) purchase.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// Create は、購入本体を登録してから明細を登録します。
func (r *repository) Create(ctx context.Context, p *purchase.Purchase) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(p.StatusCode())
	if err != nil {
		return xerrors.Wrap(err, "invalid purchase status code")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.create")).
		Clauses(daoexpr.ValueFrom(q.Purchase.StatusID, q.PurchaseStatus.WithContext(ctx).
			Select(q.PurchaseStatus.ID).
			Where(q.PurchaseStatus.Code.Eq(statusCode)))).
		Omit(
			q.Purchase.OrderedAt, q.Purchase.PaidAt, q.Purchase.CanceledAt, q.Purchase.ShippedAt, q.Purchase.DeliveredAt,
			q.Purchase.CreatedAt, q.Purchase.UpdatedAt,
		).
		Create(&model.Purchase{
			ID:             p.ID(),
			Code:           p.Code(),
			UserID:         p.UserID(),
			SubtotalAmount: int64(p.SubtotalAmount()),
			TaxAmount:      int64(p.TaxAmount()),
			ShippingFee:    int64(p.ShippingFee()),
			TotalAmount:    int64(p.TotalAmount()),
			CouponID:       p.CouponID(),
			DiscountAmount: int64(p.DiscountAmount()),
		})
	if err != nil {
		return pgerror.NormalizeError(err)
	}

	return r.insertDetails(ctx, p)
}

// FindByID は、ロックを取らずに購入本体と明細を読み出し、集約として再構築します。
// 存在しない場合は NotFound を返します。
func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*purchase.Purchase, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []joinedPurchase
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.find_by_id")).
		Select(q.Purchase.ALL, q.PurchaseStatus.Code.As("status_code")).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(q.Purchase.ID.Eq(id)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, xerrors.Wrap(apperror.ErrNotFound, purchaseNotFoundMessage)
	}

	details, err := r.findDetails(ctx, rows[0].ID)
	if err != nil {
		return nil, err
	}

	return rowToPurchase(rows[0], details)
}

// LockByCode は、購入コードで引いた購入行のみ悲観ロックし、その後に読み直した内容を明細込みで再構築して返します。
// 存在しない場合は NotFound を返します。
func (r *repository) LockByCode(ctx context.Context, code string) (*purchase.Purchase, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.lock_by_code")).
		Select(q.Purchase.ID).
		Where(q.Purchase.Code.Eq(code)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, xerrors.Wrap(apperror.ErrNotFound, purchaseNotFoundMessage)
	}

	// 状態のマスタとの結合を、ロックの文に含めてはならない。ロックを待つ間に status_id が変わると、
	// PostgreSQL は待つ前に読んだマスタの行で結合を判定し直し、購入が在るのに 0 行を返す。
	return r.FindByID(ctx, rows[0].ID)
}

// UpdatePaid は、購入の状態更新（status_id / paid_at）を渡された tx 内で実行します。
func (r *repository) UpdatePaid(ctx context.Context, p *purchase.Purchase) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(p.StatusCode())
	if err != nil {
		return xerrors.Wrap(err, "invalid purchase status code")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.update_paid")).
		Where(q.Purchase.ID.Eq(p.ID())).
		UpdateSimple(
			q.Purchase.Columns(q.Purchase.StatusID).Set(
				q.PurchaseStatus.WithContext(ctx).Select(q.PurchaseStatus.ID).Where(q.PurchaseStatus.Code.Eq(statusCode)),
			),
			daoexpr.ValueOrNull(q.Purchase.PaidAt, p.PaidAt()),
			q.Purchase.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)

	return pgerror.NormalizeError(err)
}

// UpdateShipped は、購入の状態更新（status_id / shipped_at）を渡された tx 内で実行します。
// status_id は seed の UUID を焼き込まず purchase_statuses.code から解決します（FindShippable の絞り込みも同じ方針）。
// 遷移ガードを持たない理由は docs/spec/domain/purchase.md の Repository Methods > UpdateShipped を参照
// （UpdateDelivered / UpdateCancelled も同じ）。
func (r *repository) UpdateShipped(ctx context.Context, p *purchase.Purchase) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(p.StatusCode())
	if err != nil {
		return xerrors.Wrap(err, "invalid purchase status code")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.update_shipped")).
		Where(q.Purchase.ID.Eq(p.ID())).
		UpdateSimple(
			q.Purchase.Columns(q.Purchase.StatusID).Set(
				q.PurchaseStatus.WithContext(ctx).Select(q.PurchaseStatus.ID).Where(q.PurchaseStatus.Code.Eq(statusCode)),
			),
			daoexpr.ValueOrNull(q.Purchase.ShippedAt, p.ShippedAt()),
			q.Purchase.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)

	return pgerror.NormalizeError(err)
}

// UpdateDelivered は、購入の状態更新（status_id / delivered_at）を渡された tx 内で実行します。
// status_id の解決方針・遷移ガードの扱いは UpdateShipped を参照。
func (r *repository) UpdateDelivered(ctx context.Context, p *purchase.Purchase) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(p.StatusCode())
	if err != nil {
		return xerrors.Wrap(err, "invalid purchase status code")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.update_delivered")).
		Where(q.Purchase.ID.Eq(p.ID())).
		UpdateSimple(
			q.Purchase.Columns(q.Purchase.StatusID).Set(
				q.PurchaseStatus.WithContext(ctx).Select(q.PurchaseStatus.ID).Where(q.PurchaseStatus.Code.Eq(statusCode)),
			),
			daoexpr.ValueOrNull(q.Purchase.DeliveredAt, p.DeliveredAt()),
			q.Purchase.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)

	return pgerror.NormalizeError(err)
}

// UpdateCancelled は、購入の状態更新（status_id / canceled_at）を渡された tx 内で実行します。
// status_id の解決方針・遷移ガードの扱いは UpdateShipped を参照。
func (r *repository) UpdateCancelled(ctx context.Context, p *purchase.Purchase) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(p.StatusCode())
	if err != nil {
		return xerrors.Wrap(err, "invalid purchase status code")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.update_canceled")).
		Where(q.Purchase.ID.Eq(p.ID())).
		UpdateSimple(
			q.Purchase.Columns(q.Purchase.StatusID).Set(
				q.PurchaseStatus.WithContext(ctx).Select(q.PurchaseStatus.ID).Where(q.PurchaseStatus.Code.Eq(statusCode)),
			),
			daoexpr.ValueOrNull(q.Purchase.CanceledAt, p.CanceledAt()),
			q.Purchase.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)

	return pgerror.NormalizeError(err)
}

// FindShippable は、発送可能な購入を注文日時の古い順（同時刻は購入 ID 昇順）に、明細込みで最大 limit 件返します。
func (r *repository) FindShippable(ctx context.Context, limit int32) (purchase.Purchases, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	statusCode, err := safecast.IntToInt16(purchase.StatusPaid.Code())
	if err != nil {
		return nil, xerrors.Wrap(err, "invalid purchase status code")
	}
	if err = checkLimit(ctx, limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []joinedPurchase
	err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.find_shippable")).
		Select(q.Purchase.ALL, q.PurchaseStatus.Code.As("status_code")).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(q.PurchaseStatus.Code.Eq(statusCode)).
		Order(q.Purchase.OrderedAt, q.Purchase.ID).
		Limit(int(limit)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return purchase.Purchases{}, nil
	}

	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	detailRows, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase.find_details_by_ids")).
		Where(q.PurchaseDetail.PurchaseID.In(ids...)).
		Order(q.PurchaseDetail.PurchaseID, q.PurchaseDetail.ID).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	detailsByPurchaseID, err := groupPurchaseDetails(detailRows)
	if err != nil {
		return nil, err
	}

	purchases := make(purchase.Purchases, len(rows))
	for i, row := range rows {
		entity, rerr := rowToPurchase(row, detailsByPurchaseID[row.ID])
		if rerr != nil {
			return nil, rerr
		}
		purchases[i] = entity
	}
	return purchases, nil
}

func groupPurchaseDetails(rows []*model.PurchaseDetail) (map[uuid.UUID][]purchase.PurchaseDetail, error) {
	grouped := make(map[uuid.UUID][]purchase.PurchaseDetail)
	for _, row := range rows {
		detail, err := rowToPurchaseDetail(row)
		if err != nil {
			return nil, err
		}
		grouped[row.PurchaseID] = append(grouped[row.PurchaseID], detail)
	}
	return grouped, nil
}

// FindDetailByID は、ID から購入詳細を明細とステータス名付きで返します。存在しない場合は NotFound を返します。
func (r *repository) FindDetailByID(ctx context.Context, id uuid.UUID) (*purchase.Detail, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []joinedPurchaseDetail
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.find_detail_by_id")).
		Select(q.Purchase.ALL, q.PurchaseStatus.Code.As("status_code"), q.PurchaseStatus.Name.As("status_name")).
		Join(q.PurchaseStatus, q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID)).
		Where(q.Purchase.ID.Eq(id)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, xerrors.Wrap(apperror.ErrNotFound, purchaseNotFoundMessage)
	}

	details, err := r.findDetails(ctx, rows[0].ID)
	if err != nil {
		return nil, err
	}

	return &purchase.Detail{
		ID:             rows[0].ID,
		Code:           rows[0].Code,
		UserID:         rows[0].UserID,
		StatusID:       rows[0].StatusID,
		StatusCode:     int(rows[0].StatusCode),
		StatusName:     rows[0].StatusName,
		SubtotalAmount: int(rows[0].SubtotalAmount),
		CouponID:       rows[0].CouponID,
		DiscountAmount: int(rows[0].DiscountAmount),
		TaxAmount:      int(rows[0].TaxAmount),
		ShippingFee:    int(rows[0].ShippingFee),
		TotalAmount:    int(rows[0].TotalAmount),
		Details:        details,
		OrderedAt:      rows[0].OrderedAt,
		PaidAt:         rows[0].PaidAt,
		CanceledAt:     rows[0].CanceledAt,
		ShippedAt:      rows[0].ShippedAt,
		DeliveredAt:    rows[0].DeliveredAt,
	}, nil
}

// rowToPurchaseDetail は、明細行 1 件を購入明細の値オブジェクトへ変換します。単価は価格スケール（ドル decimal）です。
func rowToPurchaseDetail(d *model.PurchaseDetail) (purchase.PurchaseDetail, error) {
	unitPrice, err := money.NewPrice(d.UnitPrice)
	if err != nil {
		return purchase.PurchaseDetail{}, pgerror.NormalizeReconstructError(err)
	}
	return purchase.NewPurchaseDetail(d.ID, purchase.PurchaseDetailAttributes{
		ProductID: d.ProductID,
		Quantity:  int(d.Quantity),
		UnitPrice: unitPrice,
	}), nil
}

func rowsToPurchaseDetails(rows []*model.PurchaseDetail) ([]purchase.PurchaseDetail, error) {
	details := make([]purchase.PurchaseDetail, len(rows))
	for i, row := range rows {
		detail, err := rowToPurchaseDetail(row)
		if err != nil {
			return nil, err
		}
		details[i] = detail
	}
	return details, nil
}

// FindStatusesByUserID は、指定ユーザーの購入が取っているステータスを重複なく返します。
// 進行中かどうかでは絞り込みません。
func (r *repository) FindStatusesByUserID(ctx context.Context, userID uuid.UUID) ([]purchase.Status, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase.find_statuses_by_user_id")).
		Select(q.PurchaseStatus.Code).
		Where(gen.Exists(q.Purchase.WithContext(ctx).
			Select(q.Purchase.ID).
			Where(q.Purchase.StatusID.EqCol(q.PurchaseStatus.ID), q.Purchase.UserID.Eq(userID)))).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowsToStatuses(rows)
}

// FindUserIDsWithPurchases は、与えたユーザー ID のうち、購入を 1 件以上持つものを重複なく返します。
func (r *repository) FindUserIDsWithPurchases(ctx context.Context, userIDs []uuid.UUID) ([]uuid.UUID, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []struct {
		UserID uuid.UUID `gorm:"column:user_id"`
	}
	err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase.find_user_ids_with_purchases")).
		Distinct(q.Purchase.UserID).
		Where(daoexpr.EqAny(q.Purchase.UserID, userIDs)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.UserID
	}
	return ids, nil
}

func (r *repository) insertDetails(ctx context.Context, p *purchase.Purchase) error {
	details := p.Details()
	rows := make([]*model.PurchaseDetail, len(details))
	for i, d := range details {
		quantity, err := safecast.IntToInt32(d.Quantity())
		if err != nil {
			return xerrors.Wrap(err, "invalid purchase detail quantity")
		}
		rows[i] = &model.PurchaseDetail{
			ID:         d.ID(),
			PurchaseID: p.ID(),
			ProductID:  d.ProductID(),
			Quantity:   quantity,
			UnitPrice:  d.UnitPrice().Decimal(),
		}
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	for batch := range slices.Chunk(rows, detailInsertBatchSize) {
		err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase.create_details")).
			Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
			Create(batch...)
		if err != nil {
			return pgerror.NormalizeError(err)
		}
	}

	return nil
}

func (r *repository) findDetails(ctx context.Context, id uuid.UUID) ([]purchase.PurchaseDetail, error) {
	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase.find_details")).
		Where(q.PurchaseDetail.PurchaseID.Eq(id)).
		Order(q.PurchaseDetail.ID).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowsToPurchaseDetails(rows)
}

func rowToPurchase(row joinedPurchase, details []purchase.PurchaseDetail) (*purchase.Purchase, error) {
	entity, err := purchase.Reconstruct(row.ID, purchase.Attributes{
		Code:           row.Code,
		UserID:         row.UserID,
		StatusID:       row.StatusID,
		StatusCode:     int(row.StatusCode),
		SubtotalAmount: int(row.SubtotalAmount),
		CouponID:       row.CouponID,
		DiscountAmount: int(row.DiscountAmount),
		TaxAmount:      int(row.TaxAmount),
		ShippingFee:    int(row.ShippingFee),
		TotalAmount:    int(row.TotalAmount),
		Details:        details,
		OrderedAt:      row.OrderedAt,
		PaidAt:         row.PaidAt,
		CanceledAt:     row.CanceledAt,
		ShippedAt:      row.ShippedAt,
		DeliveredAt:    row.DeliveredAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}

func rowsToStatuses(rows []*model.PurchaseStatus) ([]purchase.Status, error) {
	statuses := make([]purchase.Status, len(rows))
	for i, row := range rows {
		status, err := purchase.NewStatus(int(row.Code))
		if err != nil {
			return nil, err
		}
		statuses[i] = status
	}
	return statuses, nil
}

func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}
