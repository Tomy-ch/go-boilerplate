// Package purchasefixture は、DB を使う試験が前提にする購入の行を作ります。
package purchasefixture

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const (
	seedUserID              = "550e8400-e29b-41d4-a716-446655440000"
	seedUnprocessedStatusID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
)

var errOutsideTransaction = xerrors.New("ctx にトランザクションがありません")

type (
	// Purchase は、作る購入の列の値です。省いた項目の値は InsertPurchase を参照してください。
	Purchase struct {
		ID             uuid.UUID
		Code           string
		UserID         uuid.UUID
		StatusID       uuid.UUID
		SubtotalAmount int64
		TaxAmount      int64
		ShippingFee    int64
		TotalAmount    int64
		DiscountAmount int64
		CouponID       *uuid.UUID
		OrderedAt      time.Time
		PaidAt         *time.Time
		CanceledAt     *time.Time
		ShippedAt      *time.Time
		DeliveredAt    *time.Time
		CreatedAt      time.Time
		UpdatedAt      time.Time
	}

	// PurchaseDetail は、作る購入明細の列の値です。省いた項目の値は InsertPurchaseDetail を参照してください。
	PurchaseDetail struct {
		ID         uuid.UUID
		PurchaseID uuid.UUID
		ProductID  uuid.UUID
		Quantity   int32
		UnitPrice  decimal.Decimal
	}
)

// InsertPurchase は、購入を 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
// 空の Code は ID から作った値、省いた利用者と状態は seed の利用者と「未処理」になります。
// 省いた OrderedAt・CreatedAt・UpdatedAt は、それぞれトランザクションの時刻になります。
func InsertPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p Purchase) uuid.UUID {
	t.Helper()

	p = completePurchase(ctx, t, db, p)

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.insert_purchase")).
		Create(&model.Purchase{
			ID:             p.ID,
			Code:           p.Code,
			UserID:         p.UserID,
			StatusID:       p.StatusID,
			SubtotalAmount: p.SubtotalAmount,
			TaxAmount:      p.TaxAmount,
			ShippingFee:    p.ShippingFee,
			TotalAmount:    p.TotalAmount,
			DiscountAmount: p.DiscountAmount,
			CouponID:       p.CouponID,
			OrderedAt:      p.OrderedAt,
			PaidAt:         p.PaidAt,
			CanceledAt:     p.CanceledAt,
			ShippedAt:      p.ShippedAt,
			DeliveredAt:    p.DeliveredAt,
			CreatedAt:      p.CreatedAt,
			UpdatedAt:      p.UpdatedAt,
		}))

	return p.ID
}

// InsertPurchaseDetail は、購入明細を 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
// PurchaseID と ProductID は省けません。0 の Quantity は 1 になり、UnitPrice は 0 もそのまま入れます。
func InsertPurchaseDetail(ctx context.Context, t *testing.T, db driver.DatabaseDriver, d PurchaseDetail) uuid.UUID {
	t.Helper()

	d = completePurchaseDetail(t, d)

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchasefixture.insert_purchase_detail")).
		Omit(q.PurchaseDetail.CreatedAt, q.PurchaseDetail.UpdatedAt).
		Create(&model.PurchaseDetail{
			ID:         d.ID,
			PurchaseID: d.PurchaseID,
			ProductID:  d.ProductID,
			Quantity:   d.Quantity,
			UnitPrice:  d.UnitPrice,
		}))

	return d.ID
}

// ClearPurchases は、seed の分も含めて、購入と購入明細をすべて消します。
// 消した行がほかの試験から見えないよう、巻き戻すトランザクションの ctx を渡してください。トランザクションが無ければ、何も消さずに試験を失敗させます。
func ClearPurchases(ctx context.Context, t *testing.T, db driver.DatabaseDriver) {
	t.Helper()

	require.NoError(t, clearPurchases(ctx, db))
}

func clearPurchases(ctx context.Context, db driver.DatabaseDriver) error {
	g := driver.Gorm(ctx, db)
	if _, ok := g.Statement.ConnPool.(*sql.Tx); !ok {
		return errOutsideTransaction
	}

	q := query.Use(g)
	// GORM は条件の無い削除を断るので、全部の行に当たる条件を付ける。
	if _, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchasefixture.clear_purchase_details")).
		Where(q.PurchaseDetail.ID.IsNotNull()).
		Delete(); err != nil {
		return err
	}
	_, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.clear_purchases")).
		Where(q.Purchase.ID.IsNotNull()).
		Delete()

	return err
}

func completePurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p Purchase) Purchase {
	t.Helper()

	p.ID = orNew(t, p.ID)
	if p.Code == "" {
		p.Code = "code-" + p.ID.String()
	}
	if p.UserID.IsNil() {
		p.UserID = parse(t, seedUserID)
	}
	if p.StatusID.IsNil() {
		p.StatusID = parse(t, seedUnprocessedStatusID)
	}
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	if p.OrderedAt.IsZero() {
		p.OrderedAt = now
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}

	return p
}

func completePurchaseDetail(t *testing.T, d PurchaseDetail) PurchaseDetail {
	t.Helper()

	d.ID = orNew(t, d.ID)
	if d.Quantity == 0 {
		d.Quantity = 1
	}

	return d
}

func orNew(t *testing.T, id uuid.UUID) uuid.UUID {
	t.Helper()

	if !id.IsNil() {
		return id
	}
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

func parse(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}
