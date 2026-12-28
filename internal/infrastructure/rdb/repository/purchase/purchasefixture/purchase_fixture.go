// Package purchasefixture は、購入の行を用意するテスト用の関数を提供します。
package purchasefixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

const (
	seedUserID              = "550e8400-e29b-41d4-a716-446655440000"
	seedUnprocessedStatusID = "a66c996c-86b2-41d8-9bdd-9b685fb7c47d"
)

type (
	// Purchase は、用意する購入の項目です。省いた項目の値は InsertPurchase を参照してください。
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

	// PurchaseDetail は、用意する購入明細の項目です。省いた項目の値は InsertPurchaseDetail を参照してください。
	PurchaseDetail struct {
		ID         uuid.UUID
		PurchaseID uuid.UUID
		ProductID  uuid.UUID
		Quantity   int32
		UnitPrice  decimal.Decimal
	}
)

// InsertPurchase は、購入を 1 件挿入し、その ID を返します。
// 省いた ID は新しい UUID、空の Code は ID から作った値、UserID と StatusID は seed の利用者と「未処理」になります。
// 省いた OrderedAt・CreatedAt・UpdatedAt は DB の既定値になります。CreatedAt だけを渡すと、UpdatedAt も同じ値になります。
// この 3 つは、渡すと挿入の後の別の文で書くので、渡すときは、ctx のトランザクションの中で呼んでください。
func InsertPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p Purchase) uuid.UUID {
	t.Helper()

	p = completePurchase(t, p)

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.insert_purchase")).
		Omit(q.Purchase.OrderedAt, q.Purchase.CreatedAt, q.Purchase.UpdatedAt).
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
			PaidAt:         p.PaidAt,
			CanceledAt:     p.CanceledAt,
			ShippedAt:      p.ShippedAt,
			DeliveredAt:    p.DeliveredAt,
		}))

	if !p.OrderedAt.IsZero() {
		_, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.set_ordered_at")).
			Where(q.Purchase.ID.Eq(p.ID)).
			UpdateSimple(q.Purchase.OrderedAt.Value(p.OrderedAt))
		require.NoError(t, err)
	}
	if !p.CreatedAt.IsZero() {
		_, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.set_created_at")).
			Where(q.Purchase.ID.Eq(p.ID)).
			UpdateSimple(q.Purchase.CreatedAt.Value(p.CreatedAt))
		require.NoError(t, err)
	}
	if !p.UpdatedAt.IsZero() {
		_, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchasefixture.set_updated_at")).
			Where(q.Purchase.ID.Eq(p.ID)).
			UpdateSimple(q.Purchase.UpdatedAt.Value(p.UpdatedAt))
		require.NoError(t, err)
	}

	return p.ID
}

// InsertPurchaseDetail は、購入明細を 1 件挿入し、その ID を返します。PurchaseID と ProductID は省けません。
// 省いた ID は新しい UUID、0 の Quantity は 1、省いた UnitPrice は 0 になります。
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

func completePurchase(t *testing.T, p Purchase) Purchase {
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
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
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
