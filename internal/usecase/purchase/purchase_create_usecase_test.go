package purchase

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"
	mock_product "go-boilerplate/internal/domain/product/mock"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	"go-boilerplate/internal/domain/service/membership"
	domainuser "go-boilerplate/internal/domain/user"
	mock_user "go-boilerplate/internal/domain/user/mock"
	"go-boilerplate/internal/observability"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/internal/usecase/testkit"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// purchaserBaseTime は、購入者ユーザーの作成・更新日時の基準です。
var purchaserBaseTime = time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)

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

func Test_usecase_CreatePurchase(t *testing.T) {
	t.Parallel()

	productA := uuidtestkit.NewTestFromSalt(t, "cp_product")
	// activeUserLock は、購入者が在籍している（在籍ガードを通過する）ユーザー LockRepository モックを返します。
	activeUserLock := func(ctrl *gomock.Controller) *mock_user.MockLockRepository {
		r := mock_user.NewMockLockRepository(ctrl)
		r.EXPECT().LockShareByID(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, id uuid.UUID) (*domainuser.User, error) {
				return activePurchaser(t, id), nil
			},
		)
		return r
	}
	// newUsecase は、指定 mock を注入した usecase を生成するローカルヘルパーです。
	newUsecase := func(
		t *testing.T,
		userLock *mock_user.MockLockRepository,
		repo *mock_purchase.MockRepository,
		productRepo *mock_product.MockRepository,
		emit *mock_outbox.MockEmitUsecase,
	) *usecase {
		t.Helper()
		return &usecase{
			tracer: observability.NewNoopTracerFactory(t).Usecase(),
			txm:    testkit.NewMockTransactionManager(t),
			repo:   repo, productRepo: productRepo, userLock: userLock, emit: emit,
			clock: clocktestkit.NewMockClock(t, time.Date(2026, time.July, 25, 0, 0, 0, 0, time.UTC)),
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロック→生成→書き込み→emit→再検証を経て購入ビューを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 20), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			reread := rereadPurchase(t)
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(reread, nil)

			u := newUsecase(t, activeUserLock(ctrl), repo, productRepo, emit)

			view, err := u.CreatePurchase(context.Background(), CreatePurchaseParams{
				UserID:  uuidtestkit.NewTestFromSalt(t, "cp_user"),
				Details: []DetailParam{{ProductID: productA, Quantity: 2}},
			})
			require.NoError(t, err)
			assert.Equal(t, reread.Code(), view.Code)
			assert.Equal(t, reread.UserID(), view.UserID)
			assert.Equal(t, reread.StatusID(), view.StatusID)
			assert.Equal(t, reread.SubtotalAmount(), view.SubtotalAmount)
			assert.Equal(t, reread.TaxAmount(), view.TaxAmount)
			assert.Equal(t, reread.ShippingFee(), view.ShippingFee)
			assert.Equal(t, reread.TotalAmount(), view.TotalAmount)
			assert.Equal(t, reread.OrderedAt(), view.OrderedAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, reread.Details()[0].ProductID(), view.Details[0].ProductID)
			assert.True(t, reread.Details()[0].UnitPrice().Decimal().Equal(view.Details[0].UnitPrice))
		})

		t.Run("クーポンの期限の直前に始めた購入は、トランザクションに入った時に期限を過ぎていて1回やり直しても、始めた時刻で使える", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userID := uuidtestkit.NewTestFromSalt(t, "cp_deadline_user")
			c := newRedemptionCoupon(t, "cp_deadline_coupon", userID, domaincoupon.NewAllScope())
			requestedAt := c.ExpiresAt().Add(-time.Microsecond)

			// やり直しの対象になる失敗（直列化の失敗やデッドロック）の代わり。
			errRetryableTx := xerrors.New("retryable transaction failure for test")
			current := requestedAt
			clk := mock_clock.NewMockClock(ctrl)
			clk.EXPECT().Now().DoAndReturn(func() time.Time { return current }).AnyTimes()
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
					current = c.ExpiresAt()
					require.ErrorIs(t, fn(ctx), errRetryableTx)

					return fn(ctx)
				})
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), userID).Return(activePurchaser(t, userID), nil).Times(2)
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			gomock.InOrder(
				couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(nil, errRetryableTx),
				couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil),
			)
			couponRepo.EXPECT().UpdateUsed(gomock.Any(), c.ID(), requestedAt).Return(nil)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 20), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo := mock_purchase.NewMockRepository(ctrl)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, p *domainpurchase.Purchase) error {
					require.NotNil(t, p.CouponID())
					assert.Equal(t, c.ID(), *p.CouponID())
					assert.Positive(t, p.DiscountAmount())

					return nil
				})
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(rereadPurchase(t), nil)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)

			u := newUsecase(t, userLock, repo, productRepo, emit)
			u.clock, u.txm, u.couponRepo = clk, txm, couponRepo

			_, err := u.CreatePurchase(context.Background(), CreatePurchaseParams{
				UserID:   userID,
				CouponID: ptr.To(c.ID()),
				Details:  []DetailParam{{ProductID: productA, Quantity: 2}},
			})

			require.NoError(t, err)
			require.NotNil(t, c.UsedAt())
			assert.Equal(t, requestedAt, *c.UsedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		validParams := CreatePurchaseParams{
			UserID:  uuidtestkit.NewTestFromSalt(t, "cp_user_err"),
			Details: []DetailParam{{ProductID: productA, Quantity: 2}},
		}

		t.Run("在籍ガードに弾かれた場合は在庫ロック以降を行わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), validParams.UserID).
				Return(withdrawnPurchaser(t, validParams.UserID), nil)

			u := newUsecase(
				t,
				userLock,
				mock_purchase.NewMockRepository(ctrl),
				mock_product.NewMockRepository(ctrl),
				mock_outbox.NewMockEmitUsecase(ctrl),
			)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("在庫不足の場合、ErrInsufficientStockを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 1), nil)

			u := newUsecase(
				t,
				activeUserLock(ctrl),
				mock_purchase.NewMockRepository(ctrl),
				productRepo,
				mock_outbox.NewMockEmitUsecase(ctrl),
			)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, domainpurchase.ErrInsufficientStock)
		})

		t.Run("ロックした商品が廃番の場合、在庫・購入・クーポンを更新せずイベントも発行しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			products := lockedProducts(t, productA, 20)
			require.NoError(t, products[0].Discontinue(testCreatedAt.Add(time.Hour)))
			c := newRedemptionCoupon(t, "cp_discontinued_coupon", validParams.UserID, domaincoupon.NewAllScope())
			userLock := mock_user.NewMockLockRepository(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			gomock.InOrder(
				userLock.EXPECT().LockShareByID(gomock.Any(), validParams.UserID).
					Return(activePurchaser(t, validParams.UserID), nil),
				couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil),
				productRepo.EXPECT().LockByIDs(gomock.Any(), []uuid.UUID{productA}).Return(products, nil),
			)

			u := newUsecase(
				t,
				userLock,
				mock_purchase.NewMockRepository(ctrl),
				productRepo,
				mock_outbox.NewMockEmitUsecase(ctrl),
			)
			u.couponRepo = couponRepo

			_, err := u.CreatePurchase(context.Background(), CreatePurchaseParams{
				UserID:   validParams.UserID,
				CouponID: ptr.To(c.ID()),
				Details:  validParams.Details,
			})
			require.ErrorIs(t, err, domainpurchase.ErrProductDiscontinued)
		})

		t.Run("ロックした商品が非公開の場合、在庫・購入を更新せず存在しない商品と同じエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			products := lockedProducts(t, productA, 20)
			unpublish(t, products[0])
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), []uuid.UUID{productA}).Return(products, nil)

			u := newUsecase(
				t,
				activeUserLock(ctrl),
				mock_purchase.NewMockRepository(ctrl),
				productRepo,
				mock_outbox.NewMockEmitUsecase(ctrl),
			)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, domainpurchase.ErrProductNotFound)
		})

		t.Run("明細が51件の場合、トランザクションを始めずErrTooManyDetailsを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			u := newUsecase(
				t,
				mock_user.NewMockLockRepository(ctrl),
				mock_purchase.NewMockRepository(ctrl),
				mock_product.NewMockRepository(ctrl),
				mock_outbox.NewMockEmitUsecase(ctrl),
			)
			u.txm = mock_tx.NewMockManager(ctrl)
			details := make([]DetailParam, 51)
			for i := range details {
				details[i] = DetailParam{ProductID: uuidtestkit.NewTestFromSalt(t, fmt.Sprintf("cp_many_%d", i)), Quantity: 1}
			}

			_, err := u.CreatePurchase(context.Background(), CreatePurchaseParams{UserID: validParams.UserID, Details: details})
			require.ErrorIs(t, err, domainpurchase.ErrTooManyDetails)
		})

		t.Run("商品IDが重複する場合、トランザクションを始めずErrDuplicateProductIDを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			u := newUsecase(
				t,
				mock_user.NewMockLockRepository(ctrl),
				mock_purchase.NewMockRepository(ctrl),
				mock_product.NewMockRepository(ctrl),
				mock_outbox.NewMockEmitUsecase(ctrl),
			)
			u.txm = mock_tx.NewMockManager(ctrl)

			_, err := u.CreatePurchase(context.Background(), CreatePurchaseParams{
				UserID: validParams.UserID,
				Details: []DetailParam{
					{ProductID: productA, Quantity: 1},
					{ProductID: productA, Quantity: 2},
				},
			})
			require.ErrorIs(t, err, domainpurchase.ErrDuplicateProductID)
		})

		t.Run("商品の悲観ロックが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrUnavailable)

			u := newUsecase(
				t,
				activeUserLock(ctrl),
				mock_purchase.NewMockRepository(ctrl),
				productRepo,
				mock_outbox.NewMockEmitUsecase(ctrl),
			)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("CreatePurchase書き込みが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 20), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(apperror.ErrConflict)

			u := newUsecase(
				t,
				activeUserLock(ctrl),
				repo,
				productRepo,
				mock_outbox.NewMockEmitUsecase(ctrl),
			)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("outbox発行が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 20), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(rereadPurchase(t), nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, apperror.ErrInternal)

			u := newUsecase(t, activeUserLock(ctrl), repo, productRepo, emit)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("再検証の読み直しが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).Return(lockedProducts(t, productA, 20), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrNotFound)

			u := newUsecase(t, activeUserLock(ctrl), repo, productRepo, emit)

			_, err := u.CreatePurchase(context.Background(), validParams)
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

func Test_newPurchaseDraft(t *testing.T) {
	t.Parallel()

	productA := uuidtestkit.NewTestFromSalt(t, "draft_product_a")
	productB := uuidtestkit.NewTestFromSalt(t, "draft_product_b")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細と同じ並びでドメイン入力と商品ID列を組み立てる", func(t *testing.T) {
			t.Parallel()

			draft, err := newPurchaseDraft([]DetailParam{
				{ProductID: productA, Quantity: 2},
				{ProductID: productB, Quantity: 3},
			})
			require.NoError(t, err)

			require.Len(t, draft.inputs, 2)
			require.Len(t, draft.productIDs, 2)
			assert.Equal(t, []uuid.UUID{productA, productB}, draft.productIDs)
			assert.Equal(t, productA, draft.inputs[0].ProductID)
			assert.Equal(t, 2, draft.inputs[0].Quantity)
			assert.Equal(t, productB, draft.inputs[1].ProductID)
			assert.Equal(t, 3, draft.inputs[1].Quantity)
		})

		t.Run("購入ID_購入コード_各明細IDはいずれも異なる値が採番される", func(t *testing.T) {
			t.Parallel()

			draft, err := newPurchaseDraft([]DetailParam{
				{ProductID: productA, Quantity: 1},
				{ProductID: productB, Quantity: 1},
			})
			require.NoError(t, err)

			assert.False(t, draft.purchaseID.IsNil())
			assert.NotEqual(t, draft.purchaseID.String(), draft.code)
			assert.NotEqual(t, draft.inputs[0].ID, draft.inputs[1].ID)
			assert.NotEqual(t, draft.purchaseID, draft.inputs[0].ID)
		})

		t.Run("明細が空でも空のスライスを返す", func(t *testing.T) {
			t.Parallel()

			draft, err := newPurchaseDraft(nil)
			require.NoError(t, err)
			assert.Empty(t, draft.inputs)
			assert.Empty(t, draft.productIDs)
		})
	})
}

func Test_usecase_ensurePurchaserActive(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	userID := uuidtestkit.NewTestFromSalt(t, "ensure_active_user")

	newGuard := func(t *testing.T, userLock *mock_user.MockLockRepository) *usecase {
		t.Helper()
		return &usecase{tracer: observability.NewNoopTracerFactory(t).Usecase(), userLock: userLock}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在籍しているユーザーは通過する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), userID).Return(activePurchaser(t, userID), nil)

			require.NoError(t, newGuard(t, userLock).ensurePurchaserActive(ctx, userID))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会済みの購入者はErrConflictで拒否される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), userID).
				Return(withdrawnPurchaser(t, userID), nil)

			err := newGuard(t, userLock).ensurePurchaserActive(ctx, userID)
			require.ErrorIs(t, err, membership.ErrPurchaserWithdrawn)
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("購入者が存在しない場合のNotFoundはErrConflictへ写像されNotFoundへは畳まれない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)

			err := newGuard(t, userLock).ensurePurchaserActive(ctx, userID)
			require.ErrorIs(t, err, apperror.ErrConflict)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("NotFound以外はErrConflictへ化けずそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), userID).Return(nil, apperror.ErrUnavailable)

			err := newGuard(t, userLock).ensurePurchaserActive(ctx, userID)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrConflict)
		})
	})
}

func Test_toPurchaseView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入集約を出力DTOへ変換する", func(t *testing.T) {
			t.Parallel()

			entity := rereadPurchase(t)
			view := toPurchaseView(entity, nil)
			assert.Equal(t, entity.Code(), view.Code)
			assert.Equal(t, entity.UserID(), view.UserID)
			assert.Equal(t, entity.StatusID(), view.StatusID)
			assert.Equal(t, entity.SubtotalAmount(), view.SubtotalAmount)
			assert.Equal(t, entity.TaxAmount(), view.TaxAmount)
			assert.Equal(t, entity.ShippingFee(), view.ShippingFee)
			assert.Equal(t, entity.TotalAmount(), view.TotalAmount)
			assert.Equal(t, entity.OrderedAt(), view.OrderedAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, entity.Details()[0].ProductID(), view.Details[0].ProductID)
			assert.Equal(t, entity.Details()[0].Quantity(), view.Details[0].Quantity)
			assert.True(t, entity.Details()[0].UnitPrice().Decimal().Equal(view.Details[0].UnitPrice))
		})

		t.Run("クーポン適用済みの購入は値引き額と適用クーポンを写す", func(t *testing.T) {
			t.Parallel()

			entity, err := newPurchaseForCoupon(t)
			require.NoError(t, err)
			userID := uuidtestkit.NewTestFromSalt(t, "view_coupon_user")
			c := newRedemptionCoupon(t, "view_coupon", userID, domaincoupon.NewAllScope())
			require.NoError(t, entity.ApplyCoupon(c.ID(), 1000))

			view := toPurchaseView(entity, c)

			assert.Equal(t, 1000, view.DiscountAmount)
			require.NotNil(t, view.AppliedCoupon)
			assert.Equal(t, c.ID(), view.AppliedCoupon.ID)
			assert.Equal(t, c.Discount().Kind().Name(), view.AppliedCoupon.DiscountKind)
			assert.Equal(t, c.Scope().Kind().Name(), view.AppliedCoupon.ScopeKind)
		})

		t.Run("明細が無い場合、nil ではなく空の配列を返す", func(t *testing.T) {
			t.Parallel()

			view := toPurchaseView(&domainpurchase.Purchase{}, nil)

			assert.Equal(t, []PurchaseDetailView{}, view.Details)
		})
	})
}

// newPurchaseForCoupon は、クーポン適用のテストで使う購入を組み立てます。
func newPurchaseForCoupon(t *testing.T) (*domainpurchase.Purchase, error) {
	t.Helper()

	productID := uuidtestkit.NewTestFromSalt(t, "apply_product")

	return domainpurchase.New(
		uuidtestkit.NewTestFromSalt(t, "apply_purchase"),
		"apply-code-001",
		uuidtestkit.NewTestFromSalt(t, "apply_user"),
		[]domainpurchase.DetailInput{{
			ID:        uuidtestkit.NewTestFromSalt(t, "apply_detail"),
			ProductID: productID,
			Quantity:  1,
		}},
		[]domainpurchase.LockedProduct{
			domainpurchase.NewLockedProduct(productID, domainpurchase.LockedProductAttributes{
				Price:     mustPrice(t, "100"),
				Quantity:  10,
				Published: true,
			}),
		},
	)
}

func Test_toAppliedCouponView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種別を名前で写す", func(t *testing.T) {
			t.Parallel()

			userID := uuidtestkit.NewTestFromSalt(t, "view_user")
			categoryID := uuidtestkit.NewTestFromSalt(t, "view_category")
			scope, err := domaincoupon.NewCategoryScope(categoryID)
			require.NoError(t, err)
			c := newRedemptionCoupon(t, "view_coupon", userID, scope)

			got := toAppliedCouponView(c)

			require.NotNil(t, got)
			assert.Equal(t, c.ID(), got.ID)
			assert.Equal(t, "rate", got.DiscountKind)
			assert.Equal(t, "category", got.ScopeKind)
			require.NotNil(t, got.ScopeTargetID)
			assert.Equal(t, categoryID, *got.ScopeTargetID)
			assert.Nil(t, got.DiscountMaxAmount)
		})

		t.Run("値引きに上限があれば上限も写す", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewRateDiscount(decimaltestkit.MustParse(t, "0.10"))
			require.NoError(t, err)
			discount, err = discount.WithMaxAmount(2000)
			require.NoError(t, err)
			c, err := domaincoupon.New(uuidtestkit.NewTestFromSalt(t, "view_capped_coupon"), domaincoupon.Attributes{
				UserID:    uuidtestkit.NewTestFromSalt(t, "view_capped_user"),
				Discount:  discount,
				Scope:     domaincoupon.NewAllScope(),
				ExpiresAt: time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC),
				IssuedAt:  time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC),
			})
			require.NoError(t, err)

			got := toAppliedCouponView(c)

			require.NotNil(t, got)
			assert.Equal(t, ptr.To(int64(2000)), got.DiscountMaxAmount)
		})

		t.Run("未適用の場合はnilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, toAppliedCouponView(nil))
		})
	})
}

func Test_applyRedeemedCoupon(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クーポンが無い場合は何もしない", func(t *testing.T) {
			t.Parallel()

			entity, err := newPurchaseForCoupon(t)
			require.NoError(t, err)

			require.NoError(t, applyRedeemedCoupon(entity, nil, nil))
			assert.Nil(t, entity.CouponID())
		})

		t.Run("対象の明細がある場合、値引きを購入へ反映する", func(t *testing.T) {
			t.Parallel()

			entity, err := newPurchaseForCoupon(t)
			require.NoError(t, err)
			userID := uuidtestkit.NewTestFromSalt(t, "apply_ok_user")
			// カテゴリ限定にすることで、商品 ID からカテゴリ ID を引く写像が正しいことまで確かめる。
			products := lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "apply_product"), 10)
			scope, serr := domaincoupon.NewCategoryScope(products[0].Category().ID())
			require.NoError(t, serr)
			c := newRedemptionCoupon(t, "apply_ok_coupon", userID, scope)

			require.NoError(t, applyRedeemedCoupon(entity, c, products))

			require.NotNil(t, entity.CouponID())
			assert.Equal(t, c.ID(), *entity.CouponID())
			// 単価 100.00 × 数量 1 の 10% で 1000 セント。
			assert.Equal(t, 1000, entity.DiscountAmount())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の明細が無い場合、値引き0として422を返す", func(t *testing.T) {
			t.Parallel()

			entity, err := newPurchaseForCoupon(t)
			require.NoError(t, err)
			userID := uuidtestkit.NewTestFromSalt(t, "apply_user")
			scope, serr := domaincoupon.NewProductScope(uuidtestkit.NewTestFromSalt(t, "apply_other"))
			require.NoError(t, serr)
			c := newRedemptionCoupon(t, "apply_coupon", userID, scope)

			aerr := applyRedeemedCoupon(entity, c, nil)

			require.ErrorIs(t, aerr, domainpurchase.ErrZeroDiscount)
			assert.Nil(t, entity.CouponID())
		})
	})
}

func Test_usecase_createPurchaseInTx(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クーポン指定ありのとき引き換えから使用済み確定まで通して購入を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userID := uuidtestkit.NewTestFromSalt(t, "txok_user")
			productID := uuidtestkit.NewTestFromSalt(t, "txok_product")
			c := newRedemptionCoupon(t, "txok_coupon", userID, domaincoupon.NewAllScope())
			now := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

			userLock := mock_user.NewMockLockRepository(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			gomock.InOrder(
				userLock.EXPECT().LockShareByID(gomock.Any(), userID).Return(activePurchaser(t, userID), nil),
				couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil),
				productRepo.EXPECT().LockByIDs(gomock.Any(), []uuid.UUID{productID}).
					Return(lockedProducts(t, productID, 20), nil),
			)
			couponRepo.EXPECT().UpdateUsed(gomock.Any(), c.ID(), now).Return(nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo := mock_purchase.NewMockRepository(ctrl)
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			reread := rereadPurchase(t)
			repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(reread, nil)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			// payload の注文日時が読み直した集約のものであることを見ることで、
			// emit が読み直しのあとに走っていることを固定する（順序を戻す退行を赤にする）。
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, in outbox.EmitInput) (uuid.UUID, error) {
					assertPayloadOrderedAt(t, in.Payload, reread.OrderedAt())

					return uuid.UUID{}, nil
				})

			u := &usecase{
				tracer:      observability.NewNoopTracerFactory(t).Usecase(),
				repo:        repo,
				productRepo: productRepo,
				userLock:    userLock,
				couponRepo:  couponRepo,
				emit:        emit,
			}
			draft, err := newPurchaseDraft([]DetailParam{{ProductID: productID, Quantity: 2}})
			require.NoError(t, err)

			entity, redeemed, cerr := u.createPurchaseInTx(
				context.Background(),
				CreatePurchaseParams{UserID: userID, CouponID: ptr.To(c.ID())},
				draft,
				now,
			)

			require.NoError(t, cerr)
			assert.Equal(t, reread, entity)
			require.NotNil(t, redeemed)
			assert.Equal(t, c.ID(), redeemed.ID())
			assert.True(t, redeemed.IsUsed())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在籍ガードに落ちた場合、クーポンも商品も引かずエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockShareByID(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrNotFound)

			u := &usecase{
				tracer:      observability.NewNoopTracerFactory(t).Usecase(),
				userLock:    userLock,
				couponRepo:  mock_coupon.NewMockRepository(ctrl),
				productRepo: mock_product.NewMockRepository(ctrl),
			}
			draft, err := newPurchaseDraft([]DetailParam{
				{ProductID: uuidtestkit.NewTestFromSalt(t, "tx_product"), Quantity: 1},
			})
			require.NoError(t, err)

			_, _, cerr := u.createPurchaseInTx(
				context.Background(),
				CreatePurchaseParams{UserID: uuidtestkit.NewTestFromSalt(t, "tx_user")},
				draft,
				time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC),
			)

			require.Error(t, cerr)
		})
	})
}

// assertPayloadOrderedAt は、outbox payload の注文日時が期待どおりであることを確かめます。
func assertPayloadOrderedAt(t *testing.T, payload []byte, want time.Time) {
	t.Helper()

	var decoded struct {
		OrderedAt string `json:"orderedAt"`
	}
	require.NoError(t, json.Unmarshal(payload, &decoded))
	assert.Equal(t, want.Format(time.RFC3339Nano), decoded.OrderedAt)
}

func Test_usecase_emitCreated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入作成のイベントをoutboxへ積む", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)

			u := &usecase{tracer: observability.NewNoopTracerFactory(t).Usecase(), emit: emit}
			entity := rereadPurchase(t)

			require.NoError(t, u.emitCreated(context.Background(), entity))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("outboxの失敗をそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, apperror.ErrCanceled)

			u := &usecase{tracer: observability.NewNoopTracerFactory(t).Usecase(), emit: emit}
			entity := rereadPurchase(t)

			err := u.emitCreated(context.Background(), entity)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("注文日時を持たない集約は組み立てで弾き、outboxへ積まない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			u := &usecase{tracer: observability.NewNoopTracerFactory(t).Usecase(), emit: emit}
			productA := uuidtestkit.NewTestFromSalt(t, "emit_zero_product")
			entity, nerr := domainpurchase.New(
				uuidtestkit.NewTestFromSalt(t, "emit_zero_id"),
				"emit-zero-code",
				uuidtestkit.NewTestFromSalt(t, "emit_zero_user"),
				[]domainpurchase.DetailInput{{ID: uuidtestkit.NewTestFromSalt(t, "emit_zero_d"), ProductID: productA, Quantity: 1}},
				[]domainpurchase.LockedProduct{domainpurchase.NewLockedProduct(productA, domainpurchase.LockedProductAttributes{
					Price:     mustPrice(t, "800"),
					Quantity:  20,
					Published: true,
				})},
			)
			require.NoError(t, nerr)
			require.True(t, entity.OrderedAt().IsZero())

			err := u.emitCreated(context.Background(), entity)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}
