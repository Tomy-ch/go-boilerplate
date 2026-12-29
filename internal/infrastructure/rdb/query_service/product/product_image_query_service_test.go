package product

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// 既存 seed の FK 対象（products の status_id / category_id）。
const (
	seedStatusInStock = "093170fb-83a2-4864-a2b3-53236eaf3597"
	seedCategory      = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
)

// insertProductWithImage は、画像を持つ商品を挿入するヘルパーです。imagePath=nil で画像なしになります。
// deletedAt に値を渡すと、その画像は論理削除済みとして挿入されます。
func insertProductWithImage(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id, name string, imagePath *string, deletedAt *time.Time,
) {
	t.Helper()
	productID, err := uuid.Parse(id)
	require.NoError(t, err)
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: productID, Name: name, Price: decimal.FromInt(100), Quantity: 10,
	})

	if imagePath == nil {
		return
	}

	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_insert_image")).
		Omit(q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
		Create(&model.ProductImage{
			ID: uuidtestkit.NewTestFromSalt(t, "image_of_"+id), ProductID: productID, ImagePath: *imagePath, DisplaySort: 1,
			DeletedAt: deletedAt,
		}))
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したクエリサービス実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			svc, ok := New(testDB, observability.NewNoopTracerFactory(t)).(*service)
			require.True(t, ok)
			assert.Equal(t, testDB, svc.db)
			assert.NotNil(t, svc.tracer)
		})
	})
}

func Test_service_FilterExistingImagePaths(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &service{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	referenced := "products/f0000000-0000-4000-8000-000000000001.png"
	orphan := "products/f0000000-0000-4000-8000-000000000002.png"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品が参照しているパスだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000001", "画像あり商品", &referenced, nil)

				got, err := svc.FilterExistingImagePaths(ctx, []string{referenced, orphan})

				require.NoError(t, err)
				assert.Equal(t, []string{referenced}, got)
			})
		})

		t.Run("どの商品も参照していなければnilを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := svc.FilterExistingImagePaths(ctx, []string{orphan})

				require.NoError(t, err)
				assert.Nil(t, got)
			})
		})

		t.Run("複数商品が同じパスを参照していても重複させない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000002", "同一画像A", &referenced, nil)
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000003", "同一画像B", &referenced, nil)

				got, err := svc.FilterExistingImagePaths(ctx, []string{referenced})

				require.NoError(t, err)
				assert.Equal(t, []string{referenced}, got)
			})
		})

		t.Run("複数のパスのそれぞれが複数の商品から参照されていても、パスごとに1つだけ返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000006", "画像1-A", &referenced, nil)
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000007", "画像2-A", &orphan, nil)
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000008", "画像1-B", &referenced, nil)
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000009", "画像2-B", &orphan, nil)

				got, err := svc.FilterExistingImagePaths(ctx, []string{orphan, referenced})

				require.NoError(t, err)
				assert.ElementsMatch(t, []string{referenced, orphan}, got)
			})
		})

		t.Run("画像を持たない商品は結果に現れない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertProductWithImage(ctx, t, testDB, "f1000000-0000-4000-8000-000000000004", "画像なし商品", nil, nil)

				got, err := svc.FilterExistingImagePaths(ctx, []string{orphan})

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("論理削除された画像のパスは参照とみなさない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				deletedAt := time.Now()
				insertProductWithImage(
					ctx, t, testDB, "f1000000-0000-4000-8000-000000000005", "差し替え済み商品", &orphan, &deletedAt,
				)

				got, err := svc.FilterExistingImagePaths(ctx, []string{orphan})

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("パスが空なら、DBを使わずにnilを返す", func(t *testing.T) {
			t.Parallel()

			mockDB := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
			emptySvc := &service{db: mockDB, tracer: observability.NewMockInfraLayerTracer(t)}

			got, err := emptySvc.FilterExistingImagePaths(t.Context(), nil)

			require.NoError(t, err)
			assert.Nil(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := svc.FilterExistingImagePaths(ctx, []string{orphan})

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
