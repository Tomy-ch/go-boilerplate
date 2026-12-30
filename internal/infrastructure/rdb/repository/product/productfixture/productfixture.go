// Package productfixture は、DB を使う試験が前提にする商品の行を作ります。
package productfixture

import (
	"cmp"
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

const (
	seedInStockStatusID = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategoryID      = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
)

// Product は、作る商品の列の値です。ゼロ値を既定値に替えるのは、ID・名前・状態・区分・作成日時・更新日時だけです。
// 価格と在庫は 0 も正しい値なので、そのまま入れます。
type Product struct {
	ID                    uuid.UUID
	Name                  string
	Description           *string
	Price                 decimal.Decimal
	Quantity              int32
	StockWarningThreshold *int32
	StatusID              uuid.UUID
	CategoryID            uuid.UUID
	PublishedAt           *time.Time
	DiscontinuedAt        *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// InsertProduct は、商品を 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
func InsertProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p Product) uuid.UUID {
	t.Helper()

	p = complete(ctx, t, db, p)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Product.WithContext(driver.WithQueryName(ctx, "productfixture.insert_product")).
		Omit(q.Product.LockVersion).
		Create(&model.Product{
			ID:                    p.ID,
			Name:                  p.Name,
			Description:           p.Description,
			Price:                 p.Price,
			Quantity:              p.Quantity,
			StockWarningThreshold: p.StockWarningThreshold,
			StatusID:              p.StatusID,
			CategoryID:            p.CategoryID,
			PublishedAt:           p.PublishedAt,
			DiscontinuedAt:        p.DiscontinuedAt,
			CreatedAt:             p.CreatedAt,
			UpdatedAt:             p.UpdatedAt,
		}))

	return p.ID
}

func complete(ctx context.Context, t *testing.T, db driver.DatabaseDriver, p Product) Product {
	t.Helper()

	if p.ID.IsNil() {
		id, err := uuid.New()
		require.NoError(t, err)
		p.ID = id
	}
	if p.StatusID.IsNil() {
		id, err := uuid.Parse(seedInStockStatusID)
		require.NoError(t, err)
		p.StatusID = id
	}
	if p.CategoryID.IsNil() {
		id, err := uuid.Parse(seedCategoryID)
		require.NoError(t, err)
		p.CategoryID = id
	}
	p.Name = cmp.Or(p.Name, "fixture-"+p.ID.String())
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}

	return p
}
