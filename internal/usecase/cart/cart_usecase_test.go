package cart

import (
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/cart"
	mock_cart "go-boilerplate/internal/domain/cart/mock"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	mock_product "go-boilerplate/internal/domain/product/mock"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_token "go-boilerplate/internal/usecase/boundary/token/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// testSessionToken は、形式検証を通る 43 文字の base64url トークン。
const testSessionToken = "abcdefghijklmnopqrstuvwxyz0123456789-_ABCDE"

// testCreatedAt は、テスト用の商品の登録日時です。公開日時と取り違えを検出できるよう異なる値にします。
var testCreatedAt = time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)

func newPrice(t *testing.T, amount string) money.Price {
	t.Helper()
	d, err := decimal.Parse(amount)
	require.NoError(t, err)
	p, err := money.NewPrice(d)
	require.NoError(t, err)
	return p
}

// newTestProduct は、公開中の商品を組み立てるテストヘルパーです。
func newTestProduct(t *testing.T, id uuid.UUID, amount string, quantity int, images ...product.Image) *product.Product {
	t.Helper()

	status, err := product.NewStatusRef(uuidtestkit.NewTestFromSalt(t, "cart_status"), "販売中")
	require.NoError(t, err)
	category, err := product.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, "cart_category"), "家具")
	require.NoError(t, err)

	p, err := product.New(id, product.Attributes{
		Name:        "テスト商品",
		Price:       newPrice(t, amount),
		Quantity:    quantity,
		Status:      status,
		Category:    category,
		PublishedAt: ptr.To(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)),
		Images:      images,
	}, testCreatedAt)
	require.NoError(t, err)
	return p
}

func newTestProductImage(t *testing.T, salt, imagePath string, displaySort int) product.Image {
	t.Helper()

	return product.NewImage(uuidtestkit.NewTestFromSalt(t, salt), product.ImageAttributes{
		ImagePath:   imagePath,
		DisplaySort: displaySort,
	})
}

func newTestCartItem(t *testing.T, salt string, productID uuid.UUID, quantity int, lastSeen *money.Price) cart.CartItem {
	t.Helper()
	return cart.NewCartItem(uuidtestkit.NewTestFromSalt(t, salt), cart.CartItemAttributes{
		ProductID:     productID,
		Quantity:      quantity,
		AddedAt:       time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		LastSeenPrice: lastSeen,
	})
}

func newGuestCart(t *testing.T, expiresAt time.Time, items ...cart.CartItem) *cart.Cart {
	t.Helper()

	token, err := cart.NewSessionToken(testSessionToken)
	require.NoError(t, err)

	c, err := cart.Reconstruct(uuidtestkit.NewTestFromSalt(t, "cart_guest"), cart.Attributes{
		SessionToken: &token,
		Items:        items,
		ExpiresAt:    expiresAt,
	})
	require.NoError(t, err)
	return c
}

func newTestUsecase(t *testing.T, cartRepo cart.Repository, productRepo product.Repository) *usecase {
	t.Helper()
	return &usecase{
		tracer:      observability.NewNoopTracerFactory(t).Usecase(),
		cartRepo:    cartRepo,
		productRepo: productRepo,
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取った依存をそのまま保持した実装を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			txm := mock_tx.NewMockManager(ctrl)
			cartRepo := mock_cart.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			tokenGen := mock_token.NewMockGenerator(ctrl)
			clk := clocktestkit.NewMockClock(t, time.Time{})

			actual, ok := New(
				txm, cartRepo, productRepo, tokenGen, clk, observability.NewNoopTracerFactory(t),
			).(*usecase)
			require.True(t, ok)

			assert.Equal(t, txm, actual.txm)
			assert.Equal(t, cartRepo, actual.cartRepo)
			assert.Equal(t, productRepo, actual.productRepo)
			assert.Equal(t, tokenGen, actual.tokenGen)
			assert.Equal(t, clk, actual.clock)
			assert.NotNil(t, actual.tracer)
		})
	})
}

func Test_emptyCartView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細は空スライスで有効期限を持たない", func(t *testing.T) {
			t.Parallel()

			actual := emptyCartView()

			// nil ではなく空スライスであることが、JSON で null ではなく [] になる条件。
			assert.NotNil(t, actual.Items)
			assert.Empty(t, actual.Items)
			assert.Nil(t, actual.ExpiresAt)
			assert.Nil(t, actual.SessionToken)
			assert.Zero(t, actual.SubtotalAmount)
		})
	})
}

func evaluateItemWithProduct(item cart.CartItem, p *product.Product) CartItemView {
	snapshot := toSnapshots(map[uuid.UUID]*product.Product{p.ID(): p})[p.ID()]
	return evaluateItem(item, p, &snapshot)
}

func Test_evaluateItem(t *testing.T) {
	t.Parallel()

	productID := uuidtestkit.NewTestFromSalt(t, "cart_eval_product")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在庫不足かつ値上がりの観測値を渡すと判定結果がそのまま DTO へ写る", func(t *testing.T) {
			t.Parallel()

			seen := newPrice(t, "10.00")
			item := newTestCartItem(t, "cart_eval_delegate", productID, 3, &seen)

			actual := evaluateItemWithProduct(item, newTestProduct(t, productID, "12.00", 1))

			assert.Equal(t, []ItemIssue{ItemIssueInsufficientStock, ItemIssuePriceIncreased}, actual.Issues)
			require.NotNil(t, actual.AvailableQuantity)
			assert.Equal(t, 1, *actual.AvailableQuantity)
			assert.Equal(t, productID, actual.ProductID)
			assert.Equal(t, 3, actual.Quantity)
			require.NotNil(t, actual.ProductName)
			assert.Equal(t, "テスト商品", *actual.ProductName)
			require.NotNil(t, actual.UnitPrice)
			assert.Equal(t, "12", actual.UnitPrice.String())
		})

		t.Run("商品を引けない場合は商品名と単価と画像パスを持たない", func(t *testing.T) {
			t.Parallel()

			item := newTestCartItem(t, "cart_eval_notfound", productID, 2, nil)

			actual := evaluateItem(item, nil, nil)

			assert.Equal(t, []ItemIssue{ItemIssueNotFound}, actual.Issues)
			assert.Nil(t, actual.ProductName)
			assert.Nil(t, actual.UnitPrice)
			assert.Nil(t, actual.ImagePath)
			assert.Nil(t, actual.AvailableQuantity)
		})

		t.Run("商品を引けても代表画像が無い場合は画像パスを持たない", func(t *testing.T) {
			t.Parallel()

			item := newTestCartItem(t, "cart_eval_no_image", productID, 1, nil)

			actual := evaluateItemWithProduct(item, newTestProduct(t, productID, "10.00", 5))

			require.NotNil(t, actual.ProductName)
			assert.Nil(t, actual.ImagePath)
		})

		t.Run("商品が代表画像を持つ場合はそのパスを写す", func(t *testing.T) {
			t.Parallel()

			item := newTestCartItem(t, "cart_eval_images", productID, 1, nil)
			p := newTestProduct(t, productID, "10.00", 5,
				newTestProductImage(t, "cart_eval_image_first", "products/first.png", 1),
			)

			actual := evaluateItemWithProduct(item, p)

			require.NotNil(t, actual.ImagePath)
			assert.Equal(t, "products/first.png", *actual.ImagePath)
		})

		t.Run("問題が無ければ issue は null ではなく空スライスになる", func(t *testing.T) {
			t.Parallel()

			item := newTestCartItem(t, "cart_eval_ok", productID, 1, nil)

			actual := evaluateItemWithProduct(item, newTestProduct(t, productID, "10.00", 5))

			assert.NotNil(t, actual.Issues)
			assert.Empty(t, actual.Issues)
		})
	})
}

func Test_toSnapshots(t *testing.T) {
	t.Parallel()

	productID := uuidtestkit.NewTestFromSalt(t, "cart_snapshot_product")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品から判定に要る観測値だけを切り出す", func(t *testing.T) {
			t.Parallel()

			actual := toSnapshots(map[uuid.UUID]*product.Product{
				productID: newTestProduct(t, productID, "12.50", 7),
			})

			require.Len(t, actual, 1)
			require.Contains(t, actual, productID)
			assert.Equal(t, "12.5", actual[productID].Price().String())
		})

		t.Run("商品が無ければ空の表を返す", func(t *testing.T) {
			t.Parallel()

			actual := toSnapshots(nil)

			assert.NotNil(t, actual)
			assert.Empty(t, actual)
		})
	})
}

func Test_toItemIssues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドメインの値を DTO の語彙へ写す", func(t *testing.T) {
			t.Parallel()

			actual := toItemIssues([]cart.Issue{cart.IssueOutOfStock, cart.IssuePriceDecreased})

			assert.Equal(t, []ItemIssue{ItemIssueOutOfStock, ItemIssuePriceDecreased}, actual)
		})

		t.Run("空の場合は nil ではない空スライスを返す", func(t *testing.T) {
			t.Parallel()

			actual := toItemIssues(nil)

			assert.NotNil(t, actual)
			assert.Empty(t, actual)
		})
	})
}

func Test_toItemIssue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての値が DTO の語彙へ対応する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, ItemIssueNotFound, toItemIssue(cart.IssueNotFound))
			assert.Equal(t, ItemIssueUnpublished, toItemIssue(cart.IssueUnpublished))
			assert.Equal(t, ItemIssueOutOfStock, toItemIssue(cart.IssueOutOfStock))
			assert.Equal(t, ItemIssueInsufficientStock, toItemIssue(cart.IssueInsufficientStock))
			assert.Equal(t, ItemIssuePriceIncreased, toItemIssue(cart.IssuePriceIncreased))
			assert.Equal(t, ItemIssuePriceDecreased, toItemIssue(cart.IssuePriceDecreased))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応を持たない値は panic する", func(t *testing.T) {
			t.Parallel()

			assert.Panics(t, func() { _ = toItemIssue(cart.Issue("unknown")) })
		})
	})
}

func Test_evaluateItems(t *testing.T) {
	t.Parallel()

	foundID := uuidtestkit.NewTestFromSalt(t, "cart_items_found")
	missingID := uuidtestkit.NewTestFromSalt(t, "cart_items_missing")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引けた商品の価格だけを提示価格の表へ入れる", func(t *testing.T) {
			t.Parallel()

			items := []cart.CartItem{
				newTestCartItem(t, "cart_items_a", foundID, 1, nil),
				newTestCartItem(t, "cart_items_b", missingID, 1, nil),
			}
			products := map[uuid.UUID]*product.Product{
				foundID: newTestProduct(t, foundID, "10.00", 5),
			}

			views, seen := evaluateItems(items, products, toSnapshots(products))

			require.Len(t, views, 2)
			assert.Empty(t, views[0].Issues)
			assert.Equal(t, []ItemIssue{ItemIssueNotFound}, views[1].Issues)
			assert.Equal(t, map[uuid.UUID]money.Price{foundID: newPrice(t, "10.00")}, seen)
		})

		t.Run("明細が無い場合は空のViewと空の表を返す", func(t *testing.T) {
			t.Parallel()

			views, seen := evaluateItems(nil, nil, nil)

			assert.NotNil(t, views)
			assert.Empty(t, views)
			assert.Empty(t, seen)
		})
	})
}

func Test_usecase_findCart(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "cart_find_user")
	expiresAt := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認証済み主体は所有者でカートを引く", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newGuestCart(t, expiresAt)

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(expected, nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).findCart(t.Context(), Subject{UserID: &userID})
			require.NoError(t, err)

			assert.True(t, found)
			assert.Same(t, expected, actual)
		})

		t.Run("ゲスト主体はセッショントークンでカートを引く", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newGuestCart(t, expiresAt)
			token, err := cart.NewSessionToken(testSessionToken)
			require.NoError(t, err)

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindBySessionToken(gomock.Any(), token).Return(expected, nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).
				findCart(t.Context(), Subject{SessionToken: ptr.To(testSessionToken)})
			require.NoError(t, err)

			assert.True(t, found)
			assert.Same(t, expected, actual)
		})

		t.Run("認証済み主体はゲストトークンより優先される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newGuestCart(t, expiresAt)

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(expected, nil)
			cartRepo.EXPECT().FindBySessionToken(gomock.Any(), gomock.Any()).Times(0)

			actual, found, err := newTestUsecase(t, cartRepo, nil).findCart(t.Context(), Subject{
				UserID:       &userID,
				SessionToken: ptr.To(testSessionToken),
			})
			require.NoError(t, err)

			assert.True(t, found)
			assert.Same(t, expected, actual)
		})

		t.Run("主体を持たない場合はカートを引かない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), gomock.Any()).Times(0)
			cartRepo.EXPECT().FindBySessionToken(gomock.Any(), gomock.Any()).Times(0)

			actual, found, err := newTestUsecase(t, cartRepo, nil).findCart(t.Context(), Subject{})
			require.NoError(t, err)

			assert.False(t, found)
			assert.Nil(t, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("セッショントークンの形式が不正なら検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindBySessionToken(gomock.Any(), gomock.Any()).Times(0)

			_, _, err := newTestUsecase(t, cartRepo, nil).
				findCart(t.Context(), Subject{SessionToken: ptr.To(strings.Repeat("a", 10))})

			require.ErrorIs(t, err, cart.ErrInvalidSessionToken)
		})
	})
}

func Test_usecase_findProducts(t *testing.T) {
	t.Parallel()

	productID := uuidtestkit.NewTestFromSalt(t, "cart_findproducts_product")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細の商品IDで引き当てた表を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newTestProduct(t, productID, "10.00", 5)

			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{productID}).
				Return(product.Products{expected}, nil)

			items := []cart.CartItem{newTestCartItem(t, "cart_findproducts_item", productID, 1, nil)}

			actual, err := newTestUsecase(t, nil, productRepo).findProducts(t.Context(), items)
			require.NoError(t, err)

			assert.Equal(t, map[uuid.UUID]*product.Product{productID: expected}, actual)
		})

		t.Run("明細が無ければ商品を問い合わせない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), gomock.Any()).Times(0)

			actual, err := newTestUsecase(t, nil, productRepo).findProducts(t.Context(), nil)
			require.NoError(t, err)

			assert.Empty(t, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品の取得に失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("failed to find products")

			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), gomock.Any()).Return(nil, expectedErr)

			items := []cart.CartItem{newTestCartItem(t, "cart_findproducts_err", productID, 1, nil)}

			_, err := newTestUsecase(t, nil, productRepo).findProducts(t.Context(), items)

			require.ErrorIs(t, err, expectedErr)
		})
	})
}

func Test_usecase_resolveCart(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "cart_resolve_user")
	now := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効なカートをそのまま返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newGuestCart(t, now.Add(time.Hour))

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(expected, nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).resolveCart(t.Context(), Subject{UserID: &userID}, now)
			require.NoError(t, err)

			assert.True(t, found)
			assert.Same(t, expected, actual)
		})

		t.Run("カートが無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).
				Return(nil, xerrors.Wrap(apperror.ErrNotFound, "cart not found"))

			actual, found, err := newTestUsecase(t, cartRepo, nil).resolveCart(t.Context(), Subject{UserID: &userID}, now)
			require.NoError(t, err)

			assert.False(t, found)
			assert.Nil(t, actual)
		})

		t.Run("有効期限を過ぎたカートはnilを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			// SQL では絞らず取得してから判定するため、期限切れの行はここへ届く。
			expired := newGuestCart(t, now.Add(-time.Second))

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(expired, nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).resolveCart(t.Context(), Subject{UserID: &userID}, now)
			require.NoError(t, err)

			assert.False(t, found)
			assert.Nil(t, actual)
		})

		t.Run("有効期限ちょうどはまだ期限切れではない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expected := newGuestCart(t, now)

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(expected, nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).resolveCart(t.Context(), Subject{UserID: &userID}, now)
			require.NoError(t, err)

			assert.True(t, found)
			assert.Same(t, expected, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NotFound以外のエラーは伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("connection refused")

			cartRepo := mock_cart.NewMockRepository(ctrl)
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(nil, expectedErr)

			_, _, err := newTestUsecase(t, cartRepo, nil).resolveCart(t.Context(), Subject{UserID: &userID}, now)

			require.ErrorIs(t, err, expectedErr)
		})
	})
}

func Test_usecase_lockCart(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "cart_lock_user")
	now := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解決した後にロックで取り直したカートを返す", func(t *testing.T) {
			t.Parallel()

			resolved, expected := newGuestCart(t, now.Add(time.Hour)), newGuestCart(t, now.Add(time.Hour))
			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			gomock.InOrder(
				cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(resolved, nil),
				cartRepo.EXPECT().LockByID(gomock.Any(), resolved.ID()).Return(expected, nil),
			)

			actual, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.NoError(t, err)
			assert.True(t, found)
			assert.Same(t, expected, actual)
		})

		t.Run("主体を持たない場合はロックしない", func(t *testing.T) {
			t.Parallel()

			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))

			actual, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{}, now)

			require.NoError(t, err)
			assert.False(t, found)
			assert.Nil(t, actual)
		})

		t.Run("カートが無い場合はロックしない", func(t *testing.T) {
			t.Parallel()

			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).
				Return(nil, xerrors.Wrap(apperror.ErrNotFound, "cart not found"))

			actual, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.NoError(t, err)
			assert.False(t, found)
			assert.Nil(t, actual)
		})

		t.Run("有効期限を過ぎたカートはロックしない", func(t *testing.T) {
			t.Parallel()

			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(newGuestCart(t, now.Add(-time.Second)), nil)

			actual, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.NoError(t, err)
			assert.False(t, found)
			assert.Nil(t, actual)
		})

		t.Run("解決とロックの間にカートが消えていれば無いものとして返す", func(t *testing.T) {
			t.Parallel()

			resolved := newGuestCart(t, now.Add(time.Hour))
			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(resolved, nil)
			cartRepo.EXPECT().LockByID(gomock.Any(), resolved.ID()).
				Return(nil, xerrors.Wrap(apperror.ErrNotFound, "cart not found"))

			actual, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.NoError(t, err)
			assert.False(t, found)
			assert.Nil(t, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解決に失敗した場合はロックせずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			expectedErr := xerrors.New("connection refused")
			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(nil, expectedErr)

			_, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.ErrorIs(t, err, expectedErr)
			assert.False(t, found)
		})

		t.Run("ロックに失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			expectedErr := xerrors.New("lock timeout")
			resolved := newGuestCart(t, now.Add(time.Hour))
			cartRepo := mock_cart.NewMockRepository(gomock.NewController(t))
			cartRepo.EXPECT().FindByOwnerID(gomock.Any(), userID).Return(resolved, nil)
			cartRepo.EXPECT().LockByID(gomock.Any(), resolved.ID()).Return(nil, expectedErr)

			_, found, err := newTestUsecase(t, cartRepo, nil).lockCart(t.Context(), Subject{UserID: &userID}, now)

			require.ErrorIs(t, err, expectedErr)
			assert.False(t, found)
		})
	})
}

func Test_usecase_buildView(t *testing.T) {
	t.Parallel()

	var (
		productID = uuidtestkit.NewTestFromSalt(t, "build_view_product")
		now       = time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小計は提示価格を書き換える前の判定で決まる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			seen := newPrice(t, "10.00")
			c := newGuestCart(t, now.Add(time.Hour),
				newTestCartItem(t, "build_view_item", productID, 2, &seen))

			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{productID}).
				Return(product.Products{newTestProduct(t, productID, "12.50", 5)}, nil)

			actual, err := newTestUsecase(t, nil, productRepo).buildView(t.Context(), c, now)
			require.NoError(t, err)

			// 提示価格を先に書き換えると値上がりが消え、この明細が小計へ入ってしまう。
			assert.Equal(t, []ItemIssue{ItemIssuePriceIncreased}, actual.Items[0].Issues)
			assert.Zero(t, actual.SubtotalAmount)
			// 書き換えと延長は判定の後に行われる。
			assert.Equal(t, newPrice(t, "12.50"), *c.Items()[0].LastSeenPrice())
			assert.Equal(t, now.Add(cartTTL), c.ExpiresAt())
		})

		t.Run("問題の無い明細だけを合算する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			seen := newPrice(t, "10.00")
			c := newGuestCart(t, now.Add(time.Hour),
				newTestCartItem(t, "build_view_ok", productID, 3, &seen))

			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{productID}).
				Return(product.Products{newTestProduct(t, productID, "10.00", 5)}, nil)

			actual, err := newTestUsecase(t, nil, productRepo).buildView(t.Context(), c, now)
			require.NoError(t, err)

			assert.Empty(t, actual.Items[0].Issues)
			assert.Equal(t, int64(3000), actual.SubtotalAmount)
			assert.Nil(t, actual.SessionToken)
		})

		t.Run("問題のある明細は小計に入れず、商品を引けた明細だけ提示価格を更新する", func(t *testing.T) {
			t.Parallel()

			cheaperID := uuidtestkit.NewTestFromSalt(t, "build_view_cheaper_product")
			missingID := uuidtestkit.NewTestFromSalt(t, "build_view_missing_product")
			seen := newPrice(t, "10.00")
			c := newGuestCart(t, now.Add(time.Hour),
				newTestCartItem(t, "build_view_same", productID, 3, &seen),
				newTestCartItem(t, "build_view_cheaper", cheaperID, 1, &seen),
				newTestCartItem(t, "build_view_missing", missingID, 2, &seen))

			productRepo := mock_product.NewMockRepository(gomock.NewController(t))
			productRepo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{productID, cheaperID, missingID}).
				Return(product.Products{
					newTestProduct(t, productID, "10.00", 5),
					newTestProduct(t, cheaperID, "9.00", 5),
				}, nil)

			actual, err := newTestUsecase(t, nil, productRepo).buildView(t.Context(), c, now)

			require.NoError(t, err)
			require.Len(t, actual.Items, 3)
			assert.Empty(t, actual.Items[0].Issues)
			assert.Equal(t, []ItemIssue{ItemIssuePriceDecreased}, actual.Items[1].Issues)
			assert.Equal(t, []ItemIssue{ItemIssueNotFound}, actual.Items[2].Issues)
			assert.Equal(t, int64(3000), actual.SubtotalAmount)
			assert.Equal(t, ptr.To(newPrice(t, "9.00")), c.Items()[1].LastSeenPrice())
			assert.Equal(t, &seen, c.Items()[2].LastSeenPrice())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品の取得に失敗した場合はカートを進めない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("connection refused")
			c := newGuestCart(t, now.Add(time.Hour),
				newTestCartItem(t, "build_view_fail", productID, 1, nil))

			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().FindByIDs(gomock.Any(), gomock.Any()).Return(nil, expectedErr)

			_, err := newTestUsecase(t, nil, productRepo).buildView(t.Context(), c, now)

			require.ErrorIs(t, err, expectedErr)
			assert.Equal(t, now.Add(time.Hour), c.ExpiresAt())
		})

		t.Run("小計が決済の範囲を超える場合はカートを進めない", func(t *testing.T) {
			t.Parallel()

			otherID := uuidtestkit.NewTestFromSalt(t, "build_view_overflow_other")
			seen := newPrice(t, "92233720368547758.07")
			c := newGuestCart(t, now.Add(time.Hour),
				newTestCartItem(t, "build_view_overflow_a", productID, 1, &seen),
				newTestCartItem(t, "build_view_overflow_b", otherID, 1, nil))

			productRepo := mock_product.NewMockRepository(gomock.NewController(t))
			productRepo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{productID, otherID}).Return(product.Products{
				newTestProduct(t, productID, "92233720368547758.07", 5),
				newTestProduct(t, otherID, "92233720368547758.07", 5),
			}, nil)

			_, err := newTestUsecase(t, nil, productRepo).buildView(t.Context(), c, now)

			require.ErrorIs(t, err, cart.ErrSubtotalOutOfRange)
			assert.Nil(t, c.Items()[1].LastSeenPrice())
			assert.Equal(t, now.Add(time.Hour), c.ExpiresAt())
		})
	})
}
