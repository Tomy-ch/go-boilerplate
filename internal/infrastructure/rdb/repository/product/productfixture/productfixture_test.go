package productfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const productID = "f2f2f2f2-0000-4000-8000-000000000001"

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)

	return id
}

func TestInsertProduct(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	readProduct := func(ctx context.Context, t *testing.T, id uuid.UUID) *model.Product {
		t.Helper()
		q := query.Use(driver.Gorm(ctx, testDB))
		row, err := q.Product.WithContext(driver.WithQueryName(ctx, "productfixture_test.read_product")).
			Where(q.Product.ID.Eq(id)).Take()
		require.NoError(t, err)

		return row
	}

	deleteOnCleanup := func(t *testing.T, ids *[]uuid.UUID) {
		t.Helper()
		t.Cleanup(func() {
			ctx := context.Background()
			q := query.Use(driver.Gorm(ctx, testDB))
			_, err := q.Product.WithContext(driver.WithQueryName(ctx, "productfixture_test.delete_left")).Where(q.Product.ID.In(*ids...)).Delete()
			assert.NoError(t, err)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した値を、同じ名前の列に入れ、IDを返す", func(t *testing.T) {
			t.Parallel()

			price, err := decimal.Parse("12.345")
			require.NoError(t, err)
			createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 6000, time.UTC)
			deleteOnCleanup(t, &[]uuid.UUID{mustParse(t, productID)})
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				id := InsertProduct(ctx, t, testDB, Product{
					ID: mustParse(t, productID), Name: "Name", Description: new("Description"), Price: price,
					Quantity: 7, StockWarningThreshold: new(int32(3)),
					StatusID: mustParse(t, "cf02b28b-b300-446a-a7df-d85c26fa991e"), CategoryID: mustParse(t, "b39be992-fe5a-4b4c-9f98-e695f0f5101e"),
					PublishedAt: new(createdAt.Add(2 * time.Hour)), DiscontinuedAt: new(createdAt.Add(3 * time.Hour)),
					CreatedAt: createdAt, UpdatedAt: createdAt.Add(time.Hour),
				})

				got := readProduct(ctx, t, id)

				assert.Equal(t, productID, id.String())
				assert.Equal(t, productID, got.ID.String())
				assert.Equal(t, "Name", got.Name)
				assert.Equal(t, new("Description"), got.Description)
				assert.Equal(t, "12.345", got.Price.String())
				assert.Equal(t, int32(7), got.Quantity)
				assert.Equal(t, new(int32(3)), got.StockWarningThreshold)
				assert.Equal(t, "cf02b28b-b300-446a-a7df-d85c26fa991e", got.StatusID.String())
				assert.Equal(t, "b39be992-fe5a-4b4c-9f98-e695f0f5101e", got.CategoryID.String())
				assert.Equal(t, int32(1), got.LockVersion)
				require.NotNil(t, got.PublishedAt)
				require.NotNil(t, got.DiscontinuedAt)
				assert.Equal(t, "2026-01-02T05:04:05.000006Z", got.PublishedAt.UTC().Format(time.RFC3339Nano))
				assert.Equal(t, "2026-01-02T06:04:05.000006Z", got.DiscontinuedAt.UTC().Format(time.RFC3339Nano))
				assert.Equal(t, "2026-01-02T03:04:05.000006Z", got.CreatedAt.UTC().Format(time.RFC3339Nano))
				assert.Equal(t, "2026-01-02T04:04:05.000006Z", got.UpdatedAt.UTC().Format(time.RFC3339Nano))
			})
		})

		t.Run("項目を省くと、公開していない、価格と在庫が0の商品を、トランザクションの時刻で作る", func(t *testing.T) {
			t.Parallel()

			var ids []uuid.UUID
			deleteOnCleanup(t, &ids)
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				ids = append(ids, InsertProduct(ctx, t, testDB, Product{}))
				ids = append(ids, InsertProduct(ctx, t, testDB, Product{}))

				require.NotEqual(t, ids[0], ids[1])
				got := readProduct(ctx, t, ids[0])
				assert.True(t, got.Price.IsZero())
				assert.Zero(t, got.Quantity)
				assert.Equal(t, "093170fb-83a2-4864-a2b3-53236eaf3597", got.StatusID.String())
				assert.Equal(t, "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2", got.CategoryID.String())
				assert.Nil(t, got.PublishedAt)
				assert.Nil(t, got.DiscontinuedAt)
				assert.True(t, now.Equal(got.CreatedAt))
				assert.True(t, now.Equal(got.UpdatedAt))
			})

			q := query.Use(driver.Gorm(t.Context(), testDB))
			left, err := q.Product.WithContext(driver.WithQueryName(t.Context(), "productfixture_test.count_left")).
				Where(q.Product.ID.In(ids...)).Count()
			require.NoError(t, err)
			assert.Zero(t, left, "渡したトランザクションの外で行を確定させている")
		})
	})
}

func Test_complete(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成日時だけを渡すと、更新日時だけをいまの時刻で埋める", func(t *testing.T) {
			t.Parallel()

			createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := complete(ctx, t, testDB, Product{CreatedAt: createdAt})

				assert.Equal(t, createdAt, got.CreatedAt)
				assert.Equal(t, now, got.UpdatedAt)
			})
		})
	})
}
