// Package cartfixture は、DB を使う試験が前提にするカートの行を作ります。
package cartfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

const defaultLifetime = 24 * time.Hour

type (
	// Cart は、作るカートの列の値です。省いた項目の値は InsertCart を参照してください。
	Cart struct {
		ID           uuid.UUID
		UserID       *uuid.UUID
		SessionToken *string
		ExpiresAt    time.Time
	}

	// CartItem は、作るカート明細の列の値です。省いた項目の値は InsertCartItem を参照してください。
	CartItem struct {
		ID        uuid.UUID
		CartID    uuid.UUID
		ProductID uuid.UUID
		Quantity  int32
		AddedAt   time.Time
	}
)

// InsertCart は、明細の無いカートを 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
// UserID と SessionToken は、どちらか一方だけを渡せます。両方を省くと、ID から作ったトークンを持つゲストのカートになります。
// 省いた ExpiresAt は、トランザクションの時刻の 24 時間後になります。
func InsertCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Cart) uuid.UUID {
	t.Helper()

	c = completeCart(ctx, t, db, c)

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "cartfixture.insert_cart")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Create(&model.Cart{
			ID:           c.ID,
			UserID:       c.UserID,
			SessionToken: c.SessionToken,
			ExpiresAt:    c.ExpiresAt,
		}))

	return c.ID
}

// InsertCartWithItem は、productID の明細を 1 件持つカートを入れ、カートの ID を返します。
// 省いた項目の値は、カートは InsertCart、明細は InsertCartItem と同じです。
// ctx にトランザクションが無ければ、カートと明細は別々に確定します。
func InsertCartWithItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Cart, productID uuid.UUID) uuid.UUID {
	t.Helper()

	cartID := InsertCart(ctx, t, db, c)
	InsertCartItem(ctx, t, db, CartItem{CartID: cartID, ProductID: productID})

	return cartID
}

// InsertCartItem は、カート明細を 1 行入れ、ID を返します。ctx にトランザクションが無ければ、その場で確定します。
// CartID と ProductID は省けません。0 の Quantity は 1、省いた AddedAt はトランザクションの時刻になります。
func InsertCartItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, i CartItem) uuid.UUID {
	t.Helper()

	i = completeCartItem(ctx, t, db, i)

	require.NoError(t, CreateCartItem(ctx, db, i))

	return i.ID
}

// CreateCartItem は、i の値をそのまま 1 行入れ、失敗をエラーで返します。省いた項目は補いません。
func CreateCartItem(ctx context.Context, db driver.DatabaseDriver, i CartItem) error {
	q := query.Use(driver.Gorm(ctx, db))
	return q.CartItem.WithContext(driver.WithQueryName(ctx, "cartfixture.insert_cart_item")).
		Omit(q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
		Create(&model.CartItem{
			ID:        i.ID,
			CartID:    i.CartID,
			ProductID: i.ProductID,
			Quantity:  i.Quantity,
			AddedAt:   i.AddedAt,
		})
}

func completeCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, c Cart) Cart {
	t.Helper()

	c.ID = orNew(t, c.ID)
	if c.UserID == nil && c.SessionToken == nil {
		c.SessionToken = new("session-" + c.ID.String())
	}
	if c.ExpiresAt.IsZero() {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		c.ExpiresAt = now.Add(defaultLifetime)
	}

	return c
}

func completeCartItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, i CartItem) CartItem {
	t.Helper()

	i.ID = orNew(t, i.ID)
	if i.Quantity == 0 {
		i.Quantity = 1
	}
	if i.AddedAt.IsZero() {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		i.AddedAt = now
	}

	return i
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
