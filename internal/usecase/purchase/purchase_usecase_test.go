package purchase

import (
	"testing"
	"time"

	domaincoupon "go-boilerplate/internal/domain/coupon"
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"
	"go-boilerplate/internal/domain/lexicon/money"
	domainproduct "go-boilerplate/internal/domain/product"
	mock_product "go-boilerplate/internal/domain/product/mock"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	domainuser "go-boilerplate/internal/domain/user"
	mock_user "go-boilerplate/internal/domain/user/mock"
	"go-boilerplate/internal/observability"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	mock_query "go-boilerplate/internal/usecase/purchase/query/mock"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// testCreatedAt は、テスト用の商品の登録日時です。公開日時と取り違えを検出できるよう異なる値にします。
var testCreatedAt = time.Date(2025, time.December, 31, 23, 59, 58, 0, time.UTC)

// purchaserBaseTime は、購入者ユーザーの作成・更新日時の基準です。
var purchaserBaseTime = time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)

// mustPrice は、テスト用に十進文字列（ドル）から非負の money.Price を構築します。
//

func mustPrice(t *testing.T, s string) money.Price {
	t.Helper()
	p, err := money.NewPrice(decimaltestkit.MustParse(t, s))
	require.NoError(t, err)
	return p
}

// activePurchaser は、在籍している購入者のユーザーエンティティを生成するテストヘルパーです。
func activePurchaser(t *testing.T, id uuid.UUID) *domainuser.User {
	t.Helper()
	u, err := domainuser.New(id, domainuser.Attributes{
		FirstName:    "John",
		LastName:     "Doe",
		Email:        "john.doe@example.com",
		Phone:        "1234567890",
		PrefectureID: uuidtestkit.NewTestFromSalt(t, "purchaser_prefecture"),
		City:         "Shibuya",
		Street:       "1-2-3",
		PostalCode:   "150-0001",
		CreatedAt:    purchaserBaseTime,
		UpdatedAt:    purchaserBaseTime,
	})
	require.NoError(t, err)
	return u
}

// withdrawnPurchaser は、退会済みの購入者のユーザーエンティティを生成するテストヘルパーです。
func withdrawnPurchaser(t *testing.T, id uuid.UUID) *domainuser.User {
	t.Helper()
	u := activePurchaser(t, id)
	require.NoError(t, u.MarkAsDeleted(purchaserBaseTime.Add(time.Hour)))
	return u
}

// lockedProducts は、productRepo.LockByIDs が返す悲観ロック済みの商品群を生成するテストヘルパーです。
func lockedProducts(t *testing.T, id uuid.UUID, quantity int) domainproduct.Products {
	t.Helper()
	status, err := domainproduct.NewStatusRef(uuidtestkit.NewTestFromSalt(t, "locked_status"), "在庫あり")
	require.NoError(t, err)
	category, err := domainproduct.NewCategoryRef(uuidtestkit.NewTestFromSalt(t, "locked_category"), "電子機器")
	require.NoError(t, err)
	p, err := domainproduct.New(id, domainproduct.Attributes{
		Name:     "ロック対象商品",
		Price:    mustPrice(t, "800"),
		Quantity: quantity,
		Status:   status,
		Category: category,
	}, testCreatedAt)
	require.NoError(t, err)
	return domainproduct.Products{p}
}

// rereadPurchase は、repo.FindByID が返す再構築済みの購入を生成するテストヘルパーです。
func rereadPurchase(t *testing.T) *domainpurchase.Purchase {
	t.Helper()
	details := []domainpurchase.PurchaseDetail{
		domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "reread_detail"), domainpurchase.PurchaseDetailAttributes{
			ProductID: uuidtestkit.NewTestFromSalt(t, "reread_product"),
			Quantity:  2,
			UnitPrice: mustPrice(t, "800"),
		}),
	}
	p, err := domainpurchase.Reconstruct(uuidtestkit.NewTestFromSalt(t, "reread_id"), domainpurchase.Attributes{
		Code:           "reread-code",
		UserID:         uuidtestkit.NewTestFromSalt(t, "reread_user"),
		StatusID:       uuidtestkit.NewTestFromSalt(t, "reread_status"),
		StatusCode:     domainpurchase.StatusUnprocessed.Code(),
		SubtotalAmount: 160000,
		TaxAmount:      16000,
		ShippingFee:    500,
		TotalAmount:    176500,
		Details:        details,
		OrderedAt:      time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
		PaidAt:         nil,
		CanceledAt:     nil,
		ShippedAt:      nil,
		DeliveredAt:    nil,
	})
	require.NoError(t, err)
	return p
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したUsecaseを生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)
			txm := testkit.NewMockTransactionManager(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			detailQS := mock_query.NewMockPurchaseDetailQueryService(ctrl)
			feedQS := mock_query.NewMockPurchaseFeedQueryService(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			clk := clocktestkit.NewMockClock(t, time.Date(2026, time.July, 25, 0, 0, 0, 0, time.UTC))
			expected := &usecase{
				tracer:      tf.Usecase(),
				txm:         txm,
				repo:        repo,
				productRepo: productRepo,
				couponRepo:  couponRepo,
				userLock:    userLock,
				detailQS:    detailQS,
				feedQS:      feedQS,
				emit:        emit,
				clock:       clk,
				authorizer:  authorizer,
			}
			actual := New(Deps{
				Txm:         txm,
				Repo:        repo,
				ProductRepo: productRepo,
				CouponRepo:  couponRepo,
				UserLock:    userLock,
				DetailQS:    detailQS,
				FeedQS:      feedQS,
				Emit:        emit,
				Clock:       clk,
				Authorizer:  authorizer,
				Tracer:      tf,
			})
			assert.Equal(t, expected, actual)
		})
	})
}

// newRedemptionCoupon は、引き換えのテストで使う未使用のクーポンを組み立てます。
func newRedemptionCoupon(t *testing.T, salt string, userID uuid.UUID, scope domaincoupon.Scope) *domaincoupon.Coupon {
	t.Helper()

	value, err := decimal.Parse("0.10")
	require.NoError(t, err)
	discount, err := domaincoupon.NewRateDiscount(value)
	require.NoError(t, err)

	c, err := domaincoupon.New(uuidtestkit.NewTestFromSalt(t, salt), domaincoupon.Attributes{
		UserID:    userID,
		Discount:  discount,
		Scope:     scope,
		ExpiresAt: time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC),
		IssuedAt:  time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)

	return c
}
