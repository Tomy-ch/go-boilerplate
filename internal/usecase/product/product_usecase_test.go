package product

import (
	"context"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	domainproduct "go-boilerplate/internal/domain/product"
	mock_category "go-boilerplate/internal/domain/product/category/mock"
	mock_product "go-boilerplate/internal/domain/product/mock"
	mock_status "go-boilerplate/internal/domain/product/status/mock"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	mock_objectstorage "go-boilerplate/internal/usecase/boundary/objectstorage/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	mock_command "go-boilerplate/internal/usecase/product/command/mock"
	mock_query "go-boilerplate/internal/usecase/product/query/mock"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/internal/usecase/tools/paging"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// testCreatedAt は、テスト用の商品の登録日時です。公開日時と取り違えを検出できるよう異なる値にします。
var testCreatedAt = time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)

func newTestAuthn(t *testing.T) *auth.Authn {
	t.Helper()
	authn, err := auth.New("subject-1", auth.IssuerMock, nil, nil)
	require.NoError(t, err)
	resolved, err := authn.WithUserID(uuidtestkit.NewTestFromSalt(t, "authn_user"))
	require.NoError(t, err)
	return resolved
}

// mustPrice は、テスト用に十進文字列から非負の money.Price を構築します。
func mustPrice(t *testing.T, s string) money.Price {
	t.Helper()
	p, err := money.NewPrice(decimaltestkit.MustParse(t, s))
	require.NoError(t, err)
	return p
}

func newTestProduct(t *testing.T, salt string, publishedAt time.Time) *domainproduct.Product {
	t.Helper()
	status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, salt+"_status"), "在庫あり")
	require.NoError(t, err)
	category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, salt+"_category"), "電子機器")
	require.NoError(t, err)
	p, err := domainproduct.New(uuidtestkit.NewTestFromSalt(t, salt), domainproduct.Attributes{
		Name:                  "商品-" + salt,
		Description:           ptr.To("説明-" + salt),
		Price:                 mustPrice(t, "10.00"),
		Quantity:              5,
		StockWarningThreshold: ptr.To(2),
		Status:                status,
		Category:              category,
		PublishedAt:           ptr.To(publishedAt),
	}, testCreatedAt)
	require.NoError(t, err)
	return p
}

// newTestUnpublishedProduct は、未公開（公開日時なし）の商品エンティティを生成するテストヘルパーです。
// createdAt を引数に取るのは、未公開込みの一覧が登録日時で並ぶためです。
func newTestUnpublishedProduct(t *testing.T, salt string, createdAt time.Time) *domainproduct.Product {
	t.Helper()
	status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, salt+"_status"), "検討中")
	require.NoError(t, err)
	category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, salt+"_category"), "電子機器")
	require.NoError(t, err)
	p, err := domainproduct.New(uuidtestkit.NewTestFromSalt(t, salt), domainproduct.Attributes{
		Name:                  "未公開商品-" + salt,
		Description:           ptr.To("説明-" + salt),
		Price:                 mustPrice(t, "10.00"),
		Quantity:              5,
		StockWarningThreshold: ptr.To(2),
		Status:                status,
		Category:              category,
		PublishedAt:           nil,
	}, createdAt)
	require.NoError(t, err)
	return p
}

// newDefaultCursor は、first=2（limit=2）の先頭ページ用カーソルを生成するテストヘルパーです。
func newDefaultCursor(t *testing.T) *paging.Cursor {
	t.Helper()
	first := 2
	c, err := paging.NewCursor(nil, &first)
	require.NoError(t, err)
	return c
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		tf := observability.NewNoopTracerFactory(t)
		txm := mock_tx.NewMockManager(ctrl)
		repo := mock_product.NewMockRepository(ctrl)
		categoryRepo := mock_category.NewMockRepository(ctrl)
		statusRepo := mock_status.NewMockRepository(ctrl)
		storage := mock_objectstorage.NewMockStorage(ctrl)
		authorizer := mock_authz.NewMockAuthorizer(ctrl)
		clk := mock_clock.NewMockClock(ctrl)
		purchaseRepo := mock_purchase.NewMockRepository(ctrl)
		discontinueCmd := mock_command.NewMockCommandService(ctrl)
		impactQuery := mock_query.NewMockDiscontinueImpactQueryService(ctrl)

		expected := &usecase{
			tracer:                 tf.Usecase(),
			txm:                    txm,
			repo:                   repo,
			categoryRepo:           categoryRepo,
			statusRepo:             statusRepo,
			storage:                storage,
			authorizer:             authorizer,
			clock:                  clk,
			maxUploadBytes:         5242880,
			purchaseRepo:           purchaseRepo,
			discontinueCmd:         discontinueCmd,
			discontinueImpactQuery: impactQuery,
		}
		actual := New(Deps{
			Txm:                    txm,
			Repo:                   repo,
			CategoryRepo:           categoryRepo,
			StatusRepo:             statusRepo,
			Storage:                storage,
			Authorizer:             authorizer,
			Clock:                  clk,
			MaxUploadBytes:         5242880,
			PurchaseRepo:           purchaseRepo,
			DiscontinueCmd:         discontinueCmd,
			DiscontinueImpactQuery: impactQuery,
			Tracer:                 tf,
		})

		assert.Equal(t, expected, actual)
	})
}

func Test_parseProductPriceFilter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("十進文字列をPriceへ変換する", func(t *testing.T) {
			t.Parallel()

			actual, err := parseProductPriceFilter("minPrice", "10.50")

			require.NoError(t, err)
			require.NotNil(t, actual)
			assert.True(t, actual.Decimal().Equal(decimaltestkit.MustParse(t, "10.50")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数の場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			actual, err := parseProductPriceFilter("maxPrice", "-1")

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Nil(t, actual)
		})

		t.Run("長すぎる場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			actual, err := parseProductPriceFilter("minPrice", strings.Repeat("1", 41))

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Nil(t, actual)
		})
	})
}

func Test_usecase_UploadProductImage(t *testing.T) {
	t.Parallel()

	pngData := []byte("\x89PNG\r\n\x1a\n dummy image bytes")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("adminが有効な画像をアップロードし格納パスを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			storage := mock_objectstorage.NewMockStorage(ctrl)

			authorizer.EXPECT().
				Authorize(gomock.Any(), gomock.Any(), authz.ActionProductImageUpload, gomock.Any()).
				Return(nil)
			storage.EXPECT().Put(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, obj objectstorage.PutObject) (objectstorage.Path, error) {
					assert.True(t, strings.HasPrefix(obj.Key, "products/"))
					assert.True(t, strings.HasSuffix(obj.Key, ".png"))
					assert.Equal(t, "image/png", obj.ContentType)
					assert.Equal(t, "public, max-age=31536000, immutable", obj.CacheControl)
					assert.Equal(t, pngData, obj.Body)
					return objectstorage.Path(obj.Key), nil
				},
			)

			u := &usecase{tracer: lt, authorizer: authorizer, storage: storage, maxUploadBytes: 1024}
			view, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(view.Path, "products/"))
			assert.True(t, strings.HasSuffix(view.Path, ".png"))
		})

		t.Run("返したパスを使って、直後に商品を登録できる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			storage := mock_objectstorage.NewMockStorage(ctrl)
			storage.EXPECT().Put(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, obj objectstorage.PutObject) (objectstorage.Path, error) {
					return objectstorage.Path(obj.Key), nil
				},
			)
			statusID := uuidtestkit.NewTestFromSalt(t, "upload_then_create_status")
			categoryID := uuidtestkit.NewTestFromSalt(t, "upload_then_create_category")
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runInTx)
			statusRepo := mock_status.NewMockRepository(ctrl)
			statusRepo.EXPECT().FindByID(gomock.Any(), statusID).Return(mustStatus(t, statusID), nil)
			categoryRepo := mock_category.NewMockRepository(ctrl)
			categoryRepo.EXPECT().FindByID(gomock.Any(), categoryID).Return(mustCategory(t, categoryID), nil)
			var created *domainproduct.Product
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, p *domainproduct.Product) error {
					created = p
					return nil
				},
			)
			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), authorizer: authorizer, storage: storage, maxUploadBytes: 1024,
				txm: txm, statusRepo: statusRepo, categoryRepo: categoryRepo, repo: repo,
			}

			view, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})
			require.NoError(t, err)

			// 現在時刻は、アップロードの後に採番した UUIDv7 から得る。
			issuedLater, err := uuid.New()
			require.NoError(t, err)
			now, ok := issuedLater.Time()
			require.True(t, ok)
			u.clock = clocktestkit.NewMockClock(t, now)

			_, err = u.CreateProduct(context.Background(), &auth.Authn{}, CreateProductParams{
				Name: "アップロード直後の商品", Price: "1", StatusID: statusID, CategoryID: categoryID,
				Images: []ProductImageParams{{ImagePath: view.Path, DisplaySort: 1}},
			})

			require.NoError(t, err)
			require.NotNil(t, created)
			require.Len(t, created.Images(), 1)
			assert.Equal(t, view.Path, created.Images()[0].ImagePath())
		})

		t.Run("サイズ上限ちょうどの画像はアップロードできる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			storage := mock_objectstorage.NewMockStorage(ctrl)

			authorizer.EXPECT().
				Authorize(gomock.Any(), gomock.Any(), authz.ActionProductImageUpload, gomock.Any()).
				Return(nil)
			storage.EXPECT().Put(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, obj objectstorage.PutObject) (objectstorage.Path, error) {
					return objectstorage.Path(obj.Key), nil
				},
			)

			u := &usecase{
				tracer: lt, authorizer: authorizer, storage: storage,
				maxUploadBytes: int64(len(pngData)),
			}
			view, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(view.Path, "products/"))
		})

		t.Run("画像アップロードを所有者なしリソースとして認可する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			storage := mock_objectstorage.NewMockStorage(ctrl)

			authorizer.EXPECT().
				Authorize(gomock.Any(), gomock.Any(), authz.ActionProductImageUpload, authz.NewResource("product", nil)).
				Return(nil)
			storage.EXPECT().Put(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, obj objectstorage.PutObject) (objectstorage.Path, error) {
					return objectstorage.Path(obj.Key), nil
				},
			)

			u := &usecase{tracer: lt, authorizer: authorizer, storage: storage, maxUploadBytes: 1024}
			_, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("authnがnilの場合は認証エラーを返す", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			u := &usecase{tracer: lt, maxUploadBytes: 1024}

			_, err := u.UploadProductImage(context.Background(), nil,
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})

		t.Run("認可が拒否された場合は権限エラーを返す", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionProductImageUpload, authz.NewResource("product", nil)).
				Return(denied)

			u := &usecase{tracer: lt, authorizer: authorizer, maxUploadBytes: 1024}
			actual, err := u.UploadProductImage(context.Background(), authn,
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("空データは検証エラー(422)を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			u := &usecase{tracer: lt, authorizer: authorizer, maxUploadBytes: 1024}
			_, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: nil})

			require.ErrorIs(t, err, apperror.ErrValidation)
		})

		t.Run("非対応Content-Typeは415を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			u := &usecase{tracer: lt, authorizer: authorizer, maxUploadBytes: 1024}
			_, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/gif", Data: pngData})

			require.ErrorIs(t, err, apperror.ErrUnsupportedMediaType)
		})

		t.Run("サイズ超過は413を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			u := &usecase{tracer: lt, authorizer: authorizer, maxUploadBytes: 4}
			_, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.ErrorIs(t, err, apperror.ErrPayloadTooLarge)
		})

		t.Run("storageへの格納が失敗した場合はエラーをそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			storage := mock_objectstorage.NewMockStorage(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			storage.EXPECT().
				Put(gomock.Any(), gomock.Any()).
				Return(objectstorage.Path(""), apperror.ErrUnavailable)

			u := &usecase{tracer: lt, authorizer: authorizer, storage: storage, maxUploadBytes: 1024}
			_, err := u.UploadProductImage(context.Background(), &auth.Authn{},
				UploadProductImageParams{ContentType: "image/png", Data: pngData})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_parseProductListRange(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("価格と在庫数の上下限を変換する", func(t *testing.T) {
			t.Parallel()
			params := SearchFilter{
				MinPrice: ptr.To("10.50"), MaxPrice: ptr.To("99.99"),
				MinQuantity: ptr.To[int32](2), MaxQuantity: ptr.To[int32](20),
			}
			actual, err := parseProductListRange(params)
			require.NoError(t, err)
			require.NotNil(t, actual.minPrice)
			assert.True(t, actual.minPrice.Decimal().Equal(decimaltestkit.MustParse(t, "10.50")))
			require.NotNil(t, actual.maxPrice)
			assert.True(t, actual.maxPrice.Decimal().Equal(decimaltestkit.MustParse(t, "99.99")))
			assert.Equal(t, int32(2), *actual.minQuantity)
			assert.Equal(t, int32(20), *actual.maxQuantity)
		})

		t.Run("価格の下限と上限が等しい場合、単一価格の絞り込みとして受理する", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{
				MinPrice: ptr.To("10.00"), MaxPrice: ptr.To("10.00"),
			})
			require.NoError(t, err)
			require.NotNil(t, actual.minPrice)
			assert.True(t, actual.minPrice.Decimal().Equal(decimaltestkit.MustParse(t, "10.00")))
			require.NotNil(t, actual.maxPrice)
			assert.True(t, actual.maxPrice.Decimal().Equal(decimaltestkit.MustParse(t, "10.00")))
		})

		t.Run("在庫数の下限と上限が等しい場合、単一在庫数の絞り込みとして受理する", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{
				MinQuantity: ptr.To[int32](10), MaxQuantity: ptr.To[int32](10),
			})
			require.NoError(t, err)
			assert.Equal(t, int32(10), *actual.minQuantity)
			assert.Equal(t, int32(10), *actual.maxQuantity)
		})

		t.Run("在庫数の下限が0の場合、非負の境界として受理する", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinQuantity: ptr.To[int32](0)})
			require.NoError(t, err)
			assert.Equal(t, int32(0), *actual.minQuantity)
		})

		t.Run("在庫数の上限が0の場合、非負の境界として受理する", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxQuantity: ptr.To[int32](0)})
			require.NoError(t, err)
			assert.Equal(t, int32(0), *actual.maxQuantity)
		})

		t.Run("最低価格のみを指定した場合、上限を課さない", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinPrice: ptr.To("10.50")})
			require.NoError(t, err)
			require.NotNil(t, actual.minPrice)
			assert.True(t, actual.minPrice.Decimal().Equal(decimaltestkit.MustParse(t, "10.50")))
			assert.Nil(t, actual.maxPrice)
		})

		t.Run("最高価格のみを指定した場合、下限を課さない", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxPrice: ptr.To("99.99")})
			require.NoError(t, err)
			assert.Nil(t, actual.minPrice)
			require.NotNil(t, actual.maxPrice)
			assert.True(t, actual.maxPrice.Decimal().Equal(decimaltestkit.MustParse(t, "99.99")))
		})

		t.Run("最低在庫数のみを指定した場合、上限を課さない", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinQuantity: ptr.To[int32](2)})
			require.NoError(t, err)
			assert.Equal(t, int32(2), *actual.minQuantity)
			assert.Nil(t, actual.maxQuantity)
		})

		t.Run("最高在庫数のみを指定した場合、下限を課さない", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxQuantity: ptr.To[int32](20)})
			require.NoError(t, err)
			assert.Nil(t, actual.minQuantity)
			assert.Equal(t, int32(20), *actual.maxQuantity)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("categoryIdとcategoryCodesが同時指定された場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			// 一覧と件数はどちらもこの関数を通るため、ここが排他検証の実行点になる。
			categoryID := uuidtestkit.NewTestFromSalt(t, "parse_range_conflict_category")
			actual, err := parseProductListRange(SearchFilter{
				CategoryID: &categoryID, CategoryCodes: []int16{1},
			})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最低価格が非数値の場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinPrice: ptr.To("invalid")})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最低価格が長すぎる場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinPrice: ptr.To(strings.Repeat("1", 41))})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最高価格が負数の場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxPrice: ptr.To("-1")})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最高価格が長すぎる場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxPrice: ptr.To(strings.Repeat("1", 41))})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最低価格が最高価格を超える場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinPrice: ptr.To("20"), MaxPrice: ptr.To("10")})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最低在庫数が負数の場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MinQuantity: ptr.To[int32](-1)})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最高在庫数が負数の場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{MaxQuantity: ptr.To[int32](-1)})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("最低在庫数が最高在庫数を超える場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			actual, err := parseProductListRange(SearchFilter{
				MinQuantity: ptr.To[int32](20), MaxQuantity: ptr.To[int32](10),
			})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})
	})
}

func Test_usecase_CountProducts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検索条件を検証してRepositoryへ渡し一致件数を返す", func(t *testing.T) {
			t.Parallel()

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			categoryID := uuidtestkit.NewTestFromSalt(t, "count_category")
			statusID := uuidtestkit.NewTestFromSalt(t, "count_status")
			repo.EXPECT().CountPublished(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, params domainproduct.SearchFilter) (int64, error) {
					require.NotNil(t, params.CategoryID)
					assert.Equal(t, categoryID, *params.CategoryID)
					require.NotNil(t, params.StatusID)
					assert.Equal(t, statusID, *params.StatusID)
					require.NotNil(t, params.Keyword)
					assert.Equal(t, "イヤホン", *params.Keyword)
					require.NotNil(t, params.MinPrice)
					assert.True(t, params.MinPrice.Decimal().Equal(decimaltestkit.MustParse(t, "10.50")))
					require.NotNil(t, params.MaxPrice)
					assert.True(t, params.MaxPrice.Decimal().Equal(decimaltestkit.MustParse(t, "99.99")))
					require.NotNil(t, params.MinQuantity)
					assert.Equal(t, int32(2), *params.MinQuantity)
					require.NotNil(t, params.MaxQuantity)
					assert.Equal(t, int32(20), *params.MaxQuantity)
					return 7, nil
				},
			)

			u := &usecase{tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo}
			actual, err := u.CountProducts(context.Background(), nil, CountProductsParams{
				CategoryID: &categoryID, StatusID: &statusID, Keyword: ptr.To("イヤホン"),
				MinPrice: ptr.To("10.50"), MaxPrice: ptr.To("99.99"),
				MinQuantity: ptr.To[int32](2), MaxQuantity: ptr.To[int32](20),
			})

			require.NoError(t, err)
			assert.Equal(t, ProductCountView{Count: 7}, actual)
		})

		t.Run("未公開を含める指定は認可を通してからCountAllを呼ぶ", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().CountPublished(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().CountAll(gomock.Any(), gomock.Any()).Return(int64(11), nil)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.CountProducts(context.Background(), &auth.Authn{},
				CountProductsParams{IncludeUnpublished: true})
			require.NoError(t, err)
			assert.Equal(t, ProductCountView{Count: 11}, actual)
		})

		t.Run("未公開を含めない場合、認可を要求せずCountPublishedを呼ぶ", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().CountAll(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().CountPublished(gomock.Any(), gomock.Any()).Return(int64(4), nil)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.CountProducts(context.Background(), nil, CountProductsParams{})
			require.NoError(t, err)
			assert.Equal(t, ProductCountView{Count: 4}, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("範囲が不正な場合はRepositoryを呼ばずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t),
				repo:   mock_product.NewMockRepository(gomock.NewController(t)),
			}
			actual, err := u.CountProducts(context.Background(), nil, CountProductsParams{
				MinPrice: ptr.To("20"), MaxPrice: ptr.To("10"),
			})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Empty(t, actual)
		})

		t.Run("未公開を含める指定を認可が拒否した場合、数えずに拒否する", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionProductReadUnpublished, authz.NewResource("product", nil)).
				Return(denied)

			u := &usecase{
				tracer:     observability.NewMockUsecaseLayerTracer(t),
				repo:       mock_product.NewMockRepository(ctrl),
				authorizer: authorizer,
			}
			actual, err := u.CountProducts(context.Background(), authn, CountProductsParams{IncludeUnpublished: true})
			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("Repositoryのエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			expectedErr := testkit.ExpectedDBError()
			repo.EXPECT().CountPublished(gomock.Any(), gomock.Any()).Return(int64(0), expectedErr)
			u := &usecase{tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo}

			actual, err := u.CountProducts(context.Background(), nil, CountProductsParams{SearchFilter: SearchFilter{}})

			require.ErrorIs(t, err, expectedErr)
			assert.Empty(t, actual)
		})
	})
}

func Test_usecase_ListProducts(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得件数がlimitを超える場合、末尾を切り詰めてNextCursorを設定する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			p1 := newTestProduct(t, "list_p1", base)
			p2 := newTestProduct(t, "list_p2", base.Add(-time.Hour))
			p3 := newTestProduct(t, "list_p3", base.Add(-2*time.Hour))

			// first=2 なので limit+1=3 件で問い合わせ、3 件返れば次ページありと判定する。
			repo.EXPECT().
				FindPublishedList(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, params domainproduct.ListParams) (domainproduct.Products, error) {
					assert.Equal(t, int32(3), params.Limit)
					return domainproduct.Products{p1, p2, p3}, nil
				})

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(ctx, nil, ListProductsParams{Cursor: newDefaultCursor(t)})
			require.NoError(t, err)
			require.Len(t, actual.Items, 2)
			assert.Equal(t, p1.ID(), actual.Items[0].ID)
			assert.Equal(t, p2.ID(), actual.Items[1].ID)

			require.NotNil(t, actual.NextCursor)
			cursor, cErr := paging.NewCursor(actual.NextCursor, nil)
			require.NoError(t, cErr)
			decoded, dErr := decodeProductCursor(cursor)
			require.NoError(t, dErr)
			// NextCursor は切り詰め後の末尾行(p2)を指す。
			assert.Equal(t, ptr.Deref(p2.PublishedAt(), time.Time{}), decoded.publishedAt)
			assert.Equal(t, p2.ID(), decoded.id)
		})

		t.Run("未公開を含める指定は認可を通してからFindAllListを呼ぶ", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)
			unpublished := newTestUnpublishedProduct(t, "list_all_p1", base)

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).
				Return(domainproduct.Products{unpublished}, nil)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.ListProducts(context.Background(), &auth.Authn{}, ListProductsParams{
				Cursor: newDefaultCursor(t), IncludeUnpublished: true,
			})
			require.NoError(t, err)
			require.Len(t, actual.Items, 1)
			assert.Nil(t, actual.Items[0].PublishedAt)
		})

		t.Run("未公開を含める指定で次ページがある場合、未公開込みモードのカーソルを返す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)
			p1 := newTestUnpublishedProduct(t, "list_all_c1", base)
			p2 := newTestUnpublishedProduct(t, "list_all_c2", base.Add(-time.Hour))
			p3 := newTestUnpublishedProduct(t, "list_all_c3", base.Add(-2*time.Hour))

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).
				Return(domainproduct.Products{p1, p2, p3}, nil)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.ListProducts(context.Background(), &auth.Authn{}, ListProductsParams{
				Cursor: newDefaultCursor(t), IncludeUnpublished: true,
			})
			require.NoError(t, err)
			require.NotNil(t, actual.NextCursor)

			cursor, curErr := paging.NewCursor(actual.NextCursor, nil)
			require.NoError(t, curErr)
			decoded, decErr := decodeAllProductCursor(cursor)
			require.NoError(t, decErr)
			assert.Equal(t, p2.ID(), decoded.id)
		})

		t.Run("取得件数がlimit以下の場合、NextCursorはnilになる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			p1 := newTestProduct(t, "single_p1", base)
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Return(domainproduct.Products{p1}, nil)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(ctx, nil, ListProductsParams{Cursor: newDefaultCursor(t)})
			require.NoError(t, err)
			require.Len(t, actual.Items, 1)
			assert.Nil(t, actual.NextCursor)
		})

		t.Run("取得結果が0件の場合、空のItemsとnilのNextCursorを返す", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Return(domainproduct.Products{}, nil)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(ctx, nil, ListProductsParams{Cursor: newDefaultCursor(t)})
			require.NoError(t, err)
			assert.Empty(t, actual.Items)
			assert.Nil(t, actual.NextCursor)
		})

		t.Run("ゼロ値Cursor混入時もproducts末尾のpanicを避け空ItemsとnilのNextCursorを返す", func(t *testing.T) {
			t.Parallel()

			// ゼロ値 Cursor（limit=0）では Limit()=0 かつ Repository へは limit+1=1 件要求される。
			// 1 件返ると hasNext=len(1)>0=true・切り詰めで products が空になり、len(products)>0 の安全弁が
			// 無いと products[len-1] が products[-1] で panic する。安全弁により panic せず空一覧を返す。
			ctx := context.Background()
			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Return(
				domainproduct.Products{newTestProduct(t, "zero_cursor", base)}, nil,
			)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(ctx, nil, ListProductsParams{Cursor: &paging.Cursor{}})
			require.NoError(t, err)
			assert.Empty(t, actual.Items)
			assert.Nil(t, actual.NextCursor)
		})

		t.Run("フィルタ・並び順・カーソル境界がドメインのListParamsへ引き渡される", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			categoryID := uuidtestkit.NewTestFromSalt(t, "filter_category")
			statusID := uuidtestkit.NewTestFromSalt(t, "filter_status")
			keyword := "イヤホン"
			minPrice := "10.50"
			maxPrice := "99.99"
			minQuantity := int32(2)
			maxQuantity := int32(20)

			afterID := uuidtestkit.NewTestFromSalt(t, "after_id")
			afterAt := base.Add(-3 * time.Hour)
			after := paging.EncodeCursor(afterAt.Format(time.RFC3339Nano), afterID.String())

			var captured domainproduct.ListParams
			repo.EXPECT().
				FindPublishedList(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, params domainproduct.ListParams) (domainproduct.Products, error) {
					captured = params
					return domainproduct.Products{}, nil
				})

			cursor, err := paging.NewCursor(&after, nil)
			require.NoError(t, err)

			u := &usecase{tracer: lt, repo: repo}
			_, err = u.ListProducts(ctx, nil, ListProductsParams{
				CategoryID:  &categoryID,
				StatusID:    &statusID,
				Keyword:     &keyword,
				MinPrice:    &minPrice,
				MaxPrice:    &maxPrice,
				MinQuantity: &minQuantity,
				MaxQuantity: &maxQuantity,
				Cursor:      cursor,
				Ascending:   true,
			})
			require.NoError(t, err)

			assert.True(t, captured.Ascending)
			require.NotNil(t, captured.CategoryID)
			assert.Equal(t, categoryID, *captured.CategoryID)
			require.NotNil(t, captured.StatusID)
			assert.Equal(t, statusID, *captured.StatusID)
			require.NotNil(t, captured.Keyword)
			assert.Equal(t, keyword, *captured.Keyword)
			require.NotNil(t, captured.MinPrice)
			assert.True(t, captured.MinPrice.Decimal().Equal(decimaltestkit.MustParse(t, minPrice)))
			require.NotNil(t, captured.MaxPrice)
			assert.True(t, captured.MaxPrice.Decimal().Equal(decimaltestkit.MustParse(t, maxPrice)))
			require.NotNil(t, captured.MinQuantity)
			assert.Equal(t, minQuantity, *captured.MinQuantity)
			require.NotNil(t, captured.MaxQuantity)
			assert.Equal(t, maxQuantity, *captured.MaxQuantity)
			require.NotNil(t, captured.AfterPublishedAt)
			assert.Equal(t, afterAt, *captured.AfterPublishedAt)
			require.NotNil(t, captured.AfterID)
			assert.Equal(t, afterID, *captured.AfterID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開を含める指定で認証情報がnilの場合、ErrUnauthenticatedを返しRepositoryを呼ばない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			_, err := u.ListProducts(context.Background(), nil, ListProductsParams{
				Cursor: newDefaultCursor(t), IncludeUnpublished: true,
			})
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})

		t.Run("未公開を含める指定を認可が拒否した場合、Repositoryを呼ばない", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionProductReadUnpublished, authz.NewResource("product", nil)).
				Return(denied)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.ListProducts(context.Background(), authn, ListProductsParams{
				Cursor: newDefaultCursor(t), IncludeUnpublished: true,
			})
			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("cursorがnilの場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(context.Background(), nil, ListProductsParams{Cursor: nil})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("価格範囲が不正な場合、Repositoryを呼ばずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t),
				repo:   mock_product.NewMockRepository(gomock.NewController(t)),
			}
			actual, err := u.ListProducts(context.Background(), nil, ListProductsParams{
				MinPrice: ptr.To("20"), MaxPrice: ptr.To("10"),
				Cursor: newDefaultCursor(t),
			})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("カーソルの復号に失敗した場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			// キーが1つだけの不正カーソル。
			bad := paging.EncodeCursor("only-one-key")
			cursor, err := paging.NewCursor(&bad, nil)
			require.NoError(t, err)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(context.Background(), nil, ListProductsParams{Cursor: cursor})
			assert.Empty(t, actual)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("リポジトリのエラーをそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			expectedErr := testkit.ExpectedDBError()
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Return(nil, expectedErr)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.ListProducts(context.Background(), nil, ListProductsParams{Cursor: newDefaultCursor(t)})
			require.ErrorIs(t, err, expectedErr)
			assert.Empty(t, actual)
		})
	})
}

func Test_usecase_GetProduct(t *testing.T) {
	t.Parallel()

	published := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開商品を取得しProductViewへ写像して返す", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			p := newTestProduct(t, "get_product", published)
			repo.EXPECT().FindPublishedByID(gomock.Any(), p.ID()).Return(p, nil)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.GetProduct(context.Background(), nil, GetProductParams{ID: p.ID()})
			require.NoError(t, err)
			assert.Equal(t, p.ID(), actual.ID)
			assert.Equal(t, p.Name(), actual.Name)
			assert.Equal(t, p.Description(), actual.Description)
			assert.True(t, p.Price().Decimal().Equal(actual.Price))
			assert.Equal(t, p.Quantity(), actual.Quantity)
			assert.Equal(t, p.StockWarningThreshold(), actual.StockWarningThreshold)
			assert.Equal(t, p.Status().ID(), actual.StatusID)
			assert.Equal(t, p.Status().Name(), actual.StatusName)
			assert.Equal(t, p.Category().ID(), actual.CategoryID)
			assert.Equal(t, p.Category().Name(), actual.CategoryName)
			assert.Equal(t, p.PublishedAt(), actual.PublishedAt)
			assert.Equal(t, p.Version(), actual.Version)
		})

		t.Run("未公開を含める指定は認可を通してからFindByIDを呼ぶ", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)
			unpublished := newTestUnpublishedProduct(t, "get_all_p1", base)

			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindPublishedByID(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().FindByID(gomock.Any(), unpublished.ID()).Return(unpublished, nil)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.GetProduct(context.Background(), &auth.Authn{},
				GetProductParams{ID: unpublished.ID(), IncludeUnpublished: true})
			require.NoError(t, err)
			assert.Equal(t, unpublished.ID(), actual.ID)
			assert.Nil(t, actual.PublishedAt)
		})

		t.Run("未公開を含める指定を認可が拒否した場合、商品を引かずに拒否する", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionProductReadUnpublished, authz.NewResource("product", nil)).
				Return(denied)
			repo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Times(0)
			repo.EXPECT().FindPublishedByID(gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), repo: repo, authorizer: authorizer,
			}
			actual, err := u.GetProduct(context.Background(), authn,
				GetProductParams{ID: uuidtestkit.NewTestFromSalt(t, "get_all_denied"), IncludeUnpublished: true})
			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Repositoryが未存在・非公開でNotFoundを返す場合_そのまま伝播する", func(t *testing.T) {
			t.Parallel()

			lt := observability.NewMockUsecaseLayerTracer(t)
			repo := mock_product.NewMockRepository(gomock.NewController(t))

			id := uuidtestkit.NewTestFromSalt(t, "get_product_missing")
			repo.EXPECT().FindPublishedByID(gomock.Any(), id).Return(nil, apperror.ErrNotFound)

			u := &usecase{tracer: lt, repo: repo}
			actual, err := u.GetProduct(context.Background(), nil, GetProductParams{ID: id})
			require.ErrorIs(t, err, apperror.ErrNotFound)
			assert.Equal(t, ProductView{}, actual)
		})
	})
}

func Test_toProductView(t *testing.T) {
	t.Parallel()

	published := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エンティティの属性とステータス・カテゴリの名称を展開したDTOへ変換する", func(t *testing.T) {
			t.Parallel()

			status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, "to_view_status"), "在庫あり")
			require.NoError(t, err)
			category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, "to_view_category"), "電子機器")
			require.NoError(t, err)
			p, err := domainproduct.Reconstruct(uuidtestkit.NewTestFromSalt(t, "to_view"), domainproduct.Attributes{
				Name:                  "商品-to_view",
				Description:           ptr.To("説明-to_view"),
				Price:                 mustPrice(t, "12.34"),
				Quantity:              5,
				StockWarningThreshold: ptr.To(2),
				Status:                status,
				Category:              category,
				PublishedAt:           ptr.To(published),
				Images: []domainproduct.Image{
					domainproduct.NewImage(
						uuidtestkit.NewTestFromSalt(t, "to_view_image"),
						domainproduct.ImageAttributes{ImagePath: "products/to_view.png", DisplaySort: 1},
					),
				},
			}, 7, testCreatedAt)
			require.NoError(t, err)

			actual := toProductView(p)

			assert.Equal(t, p.ID(), actual.ID)
			assert.Equal(t, "商品-to_view", actual.Name)
			require.NotNil(t, actual.Description)
			assert.Equal(t, "説明-to_view", *actual.Description)
			assert.Equal(t, "12.34", actual.Price.String())
			assert.Equal(t, 5, actual.Quantity)
			require.NotNil(t, actual.StockWarningThreshold)
			assert.Equal(t, 2, *actual.StockWarningThreshold)
			assert.Equal(t, status.ID(), actual.StatusID)
			assert.Equal(t, "在庫あり", actual.StatusName)
			assert.Equal(t, category.ID(), actual.CategoryID)
			assert.Equal(t, "電子機器", actual.CategoryName)
			require.NotNil(t, actual.PublishedAt)
			assert.Equal(t, published, *actual.PublishedAt)
			require.Len(t, actual.Images, 1)
			assert.Equal(t, "products/to_view.png", actual.Images[0].Path)
			assert.Equal(t, 1, actual.Images[0].DisplaySort)
			assert.Equal(t, 7, actual.Version)
		})

		t.Run("任意項目が未設定のエンティティはDTOでもnilのまま変換する", func(t *testing.T) {
			t.Parallel()

			status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, "to_view_nil_status"), "在庫なし")
			require.NoError(t, err)
			category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, "to_view_nil_category"), "書籍")
			require.NoError(t, err)
			p, err := domainproduct.New(uuidtestkit.NewTestFromSalt(t, "to_view_nil"), domainproduct.Attributes{
				Name:     "商品-to_view_nil",
				Price:    mustPrice(t, "0.00"),
				Quantity: 0,
				Status:   status,
				Category: category,
			}, testCreatedAt)
			require.NoError(t, err)

			actual := toProductView(p)

			assert.Nil(t, actual.Description)
			assert.Nil(t, actual.StockWarningThreshold)
			assert.Nil(t, actual.PublishedAt)
			assert.Empty(t, actual.Images)
			assert.Equal(t, "在庫なし", actual.StatusName)
		})
	})
}

// newUnpublishedTestProduct は、公開日時を持たない商品エンティティを構築します。
func newUnpublishedTestProduct(t *testing.T, salt string) *domainproduct.Product {
	t.Helper()
	status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, salt+"_status"), "在庫あり")
	require.NoError(t, err)
	category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, salt+"_category"), "電子機器")
	require.NoError(t, err)
	p, err := domainproduct.New(uuidtestkit.NewTestFromSalt(t, salt), domainproduct.Attributes{
		Name:                  "商品-" + salt,
		Description:           ptr.To("説明-" + salt),
		Price:                 mustPrice(t, "10.00"),
		Quantity:              5,
		StockWarningThreshold: ptr.To(2),
		Status:                status,
		Category:              category,
		PublishedAt:           nil,
	}, testCreatedAt)
	require.NoError(t, err)
	return p
}

func Test_ensurePublished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて公開中の場合、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			products := domainproduct.Products{
				newTestProduct(t, "published_a", publishedAt),
				newTestProduct(t, "published_b", publishedAt),
			}

			assert.NoError(t, ensurePublished(products))
		})

		t.Run("空の場合、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			assert.NoError(t, ensurePublished(domainproduct.Products{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開が混じる場合、SQLとドメイン定義の乖離としてエラーを返す", func(t *testing.T) {
			t.Parallel()

			publishedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			products := domainproduct.Products{
				newTestProduct(t, "published_c", publishedAt),
				newUnpublishedTestProduct(t, "drifted"),
			}

			err := ensurePublished(products)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), uuidtestkit.NewTestFromSalt(t, "drifted").String())
		})
	})
}

func Test_toProductImageItemViews(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約が保持する並びのまま出力DTOへ変換する", func(t *testing.T) {
			t.Parallel()

			images := []domainproduct.Image{
				domainproduct.NewImage(
					uuidtestkit.NewTestFromSalt(t, "item_view_1"),
					domainproduct.ImageAttributes{ImagePath: "products/a.png", DisplaySort: 1},
				),
				domainproduct.NewImage(
					uuidtestkit.NewTestFromSalt(t, "item_view_2"),
					domainproduct.ImageAttributes{ImagePath: "products/b.png", DisplaySort: 5},
				),
			}

			actual := toProductImageItemViews(images)

			require.Len(t, actual, 2)
			assert.Equal(t, ProductImageItemView{Path: "products/a.png", DisplaySort: 1}, actual[0])
			assert.Equal(t, ProductImageItemView{Path: "products/b.png", DisplaySort: 5}, actual[1])
		})

		t.Run("画像が空の場合、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, toProductImageItemViews(nil))
		})
	})
}

func Test_validateMasterFilter(t *testing.T) {
	t.Parallel()

	categoryID := uuidtestkit.NewTestFromSalt(t, "validate_master_filter_category")
	statusID := uuidtestkit.NewTestFromSalt(t, "validate_master_filter_status")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も指定されていない場合、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validateMasterFilter(SearchFilter{}))
		})

		t.Run("IDだけを指定した場合、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validateMasterFilter(SearchFilter{CategoryID: &categoryID, StatusID: &statusID}))
		})

		t.Run("コードだけを指定した場合、エラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validateMasterFilter(SearchFilter{
				CategoryCodes: []int16{1, 2}, StatusCodes: []int16{3},
			}))
		})

		t.Run("片方はID、もう片方はコードという組み合わせは許容する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validateMasterFilter(SearchFilter{CategoryID: &categoryID, StatusCodes: []int16{3}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("categoryIdとcategoryCodesを同時に指定した場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			err := validateMasterFilter(SearchFilter{CategoryID: &categoryID, CategoryCodes: []int16{1}})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("statusIdとstatusCodesを同時に指定した場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			err := validateMasterFilter(SearchFilter{StatusID: &statusID, StatusCodes: []int16{1}})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})
	})
}

func Test_toDomainSearchFilter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検索条件と検証済みの範囲条件をドメインの検索条件へ写像する", func(t *testing.T) {
			t.Parallel()

			categoryID := uuidtestkit.NewTestFromSalt(t, "to_domain_filter_category")
			statusID := uuidtestkit.NewTestFromSalt(t, "to_domain_filter_status")
			keyword := "イヤホン"
			minPrice := mustPrice(t, "10.00")
			maxPrice := mustPrice(t, "20.00")

			actual := toDomainSearchFilter(
				SearchFilter{
					CategoryID:    &categoryID,
					StatusID:      &statusID,
					CategoryCodes: []int16{1, 2},
					StatusCodes:   []int16{5},
					Keyword:       &keyword,
				},
				productListRange{
					minPrice:    &minPrice,
					maxPrice:    &maxPrice,
					minQuantity: ptr.To(int32(1)),
					maxQuantity: ptr.To(int32(9)),
				},
			)

			assert.Equal(t, domainproduct.SearchFilter{
				CategoryID:    &categoryID,
				StatusID:      &statusID,
				CategoryCodes: []int16{1, 2},
				StatusCodes:   []int16{5},
				Keyword:       &keyword,
				MinPrice:      &minPrice,
				MaxPrice:      &maxPrice,
				MinQuantity:   ptr.To(int32(1)),
				MaxQuantity:   ptr.To(int32(9)),
			}, actual)
		})

		t.Run("範囲条件のみを持つ場合、検索条件側のフィールドは埋まらない", func(t *testing.T) {
			t.Parallel()

			// 2 つの入力（SearchFilter と productListRange）が互いに独立して写ることを、
			// 片方だけ値を持つ組み合わせで確かめる。両方を埋めたケースだけでは取り違えが隠れる。
			actual := toDomainSearchFilter(SearchFilter{}, productListRange{minQuantity: ptr.To(int32(3))})

			assert.Equal(t, domainproduct.SearchFilter{MinQuantity: ptr.To(int32(3))}, actual)
		})

		t.Run("検索条件のみを持つ場合、範囲側のフィールドは埋まらない", func(t *testing.T) {
			t.Parallel()

			actual := toDomainSearchFilter(SearchFilter{CategoryCodes: []int16{7}}, productListRange{})

			assert.Equal(t, domainproduct.SearchFilter{CategoryCodes: []int16{7}}, actual)
		})
	})
}

func Test_usecase_authorizeUnpublishedRead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開を含めない場合、認証も認可も要求しない", func(t *testing.T) {
			t.Parallel()

			authorizer := mock_authz.NewMockAuthorizer(gomock.NewController(t))
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{authorizer: authorizer}
			require.NoError(t, u.authorizeUnpublishedRead(context.Background(), nil, false))
		})

		t.Run("未公開を含める場合、所有者なしリソースでAuthorizerへ委ねる", func(t *testing.T) {
			t.Parallel()

			authorizer := mock_authz.NewMockAuthorizer(gomock.NewController(t))
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ *auth.Authn, action authz.Action, resource *authz.Resource) error {
					assert.Equal(t, authz.ActionProductReadUnpublished, action)
					assert.Equal(t, authz.NewResource("product", nil), resource)
					return nil
				},
			)

			u := &usecase{authorizer: authorizer}
			require.NoError(t, u.authorizeUnpublishedRead(context.Background(), &auth.Authn{}, true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開を含める指定で認証情報がnilの場合、ErrUnauthenticatedを返し認可を呼ばない", func(t *testing.T) {
			t.Parallel()

			authorizer := mock_authz.NewMockAuthorizer(gomock.NewController(t))
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{authorizer: authorizer}
			require.ErrorIs(t,
				u.authorizeUnpublishedRead(context.Background(), nil, true), apperror.ErrUnauthenticated)
		})

		t.Run("Authorizerが拒否した場合、その理由をそのまま返す", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			authorizer := mock_authz.NewMockAuthorizer(gomock.NewController(t))
			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionProductReadUnpublished, authz.NewResource("product", nil)).
				Return(denied)

			u := &usecase{authorizer: authorizer}
			require.ErrorIs(t,
				u.authorizeUnpublishedRead(context.Background(), authn, true), denied)
		})
	})
}

func Test_usecase_findPublishedPage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カーソル境界を公開日時とIDでRepositoryへ渡す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			p1 := newTestProduct(t, "find_pub_p1", base)

			encoded := encodeProductCursor(p1)
			cursor, err := paging.NewCursor(&encoded, ptr.To(2))
			require.NoError(t, err)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, params domainproduct.ListParams) (domainproduct.Products, error) {
					require.NotNil(t, params.AfterPublishedAt)
					assert.Equal(t, base, *params.AfterPublishedAt)
					require.NotNil(t, params.AfterID)
					assert.Equal(t, p1.ID(), *params.AfterID)
					assert.Equal(t, int32(3), params.Limit)
					return domainproduct.Products{p1}, nil
				},
			)

			u := &usecase{repo: repo}
			actual, findErr := u.findPublishedPage(
				context.Background(), ListProductsParams{Cursor: cursor}, productListRange{},
			)
			require.NoError(t, findErr)
			assert.Equal(t, domainproduct.Products{p1}, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未公開込みモードのカーソルを渡された場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			encoded := encodeAllProductCursor(newTestUnpublishedProduct(t, "find_pub_cross", base))
			cursor, err := paging.NewCursor(&encoded, ptr.To(2))
			require.NoError(t, err)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{repo: repo}
			_, findErr := u.findPublishedPage(
				context.Background(), ListProductsParams{Cursor: cursor}, productListRange{},
			)
			require.ErrorIs(t, findErr, apperror.ErrInvalidArgument)
		})

		t.Run("Repositoryが返した公開済み一覧に未公開が混ざる場合、整合性異常を返す", func(t *testing.T) {
			t.Parallel()

			cursor := newDefaultCursor(t)
			base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			unpublished := newTestUnpublishedProduct(t, "find_pub_leak", base)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindPublishedList(gomock.Any(), gomock.Any()).
				Return(domainproduct.Products{unpublished}, nil)

			u := &usecase{repo: repo}
			_, findErr := u.findPublishedPage(
				context.Background(), ListProductsParams{Cursor: cursor}, productListRange{},
			)
			require.ErrorIs(t, findErr, apperror.ErrInternal)
		})
	})
}

func Test_usecase_findAllPage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カーソル境界を登録日時とIDでRepositoryへ渡す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)
			p1 := newTestUnpublishedProduct(t, "find_all_p1", base)

			encoded := encodeAllProductCursor(p1)
			cursor, err := paging.NewCursor(&encoded, ptr.To(2))
			require.NoError(t, err)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, params domainproduct.AllListParams) (domainproduct.Products, error) {
					require.NotNil(t, params.AfterCreatedAt)
					assert.Equal(t, base, *params.AfterCreatedAt)
					require.NotNil(t, params.AfterID)
					assert.Equal(t, p1.ID(), *params.AfterID)
					assert.Equal(t, int32(3), params.Limit)
					return domainproduct.Products{p1}, nil
				},
			)

			u := &usecase{repo: repo}
			actual, findErr := u.findAllPage(
				context.Background(), ListProductsParams{Cursor: cursor}, productListRange{},
			)
			require.NoError(t, findErr)
			assert.Equal(t, domainproduct.Products{p1}, actual)
		})

		t.Run("未公開の商品を除外せずそのまま返す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)
			unpublished := newTestUnpublishedProduct(t, "find_all_keep", base)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).
				Return(domainproduct.Products{unpublished}, nil)

			u := &usecase{repo: repo}
			actual, findErr := u.findAllPage(
				context.Background(), ListProductsParams{Cursor: newDefaultCursor(t)}, productListRange{},
			)
			require.NoError(t, findErr)
			require.Len(t, actual, 1)
			assert.Nil(t, actual[0].PublishedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定モードのカーソルを渡された場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			encoded := encodeProductCursor(newTestProduct(t, "find_all_cross", base))
			cursor, err := paging.NewCursor(&encoded, ptr.To(2))
			require.NoError(t, err)

			repo := mock_product.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindAllList(gomock.Any(), gomock.Any()).Times(0)

			u := &usecase{repo: repo}
			_, findErr := u.findAllPage(
				context.Background(), ListProductsParams{Cursor: cursor}, productListRange{},
			)
			require.ErrorIs(t, findErr, apperror.ErrInvalidArgument)
		})
	})
}
