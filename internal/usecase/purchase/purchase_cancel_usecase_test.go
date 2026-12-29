package purchase

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"
	mock_product "go-boilerplate/internal/domain/product/mock"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	"go-boilerplate/internal/observability"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_usecase_CancelPurchase(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "cancel_uc_user")
	purchaseID := uuidtestkit.NewTestFromSalt(t, "cancel_uc_id")
	purchaseCode := "cancel-uc-code"

	// lockable は、repo.LockByCode が返す再構築済み購入を生成するローカルヘルパーです。
	lockable := func(t *testing.T, owner uuid.UUID, status domainpurchase.Status) *domainpurchase.Purchase {
		t.Helper()
		details := []domainpurchase.PurchaseDetail{
			domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "cancel_uc_d1"), domainpurchase.PurchaseDetailAttributes{
				ProductID: uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"),
				Quantity:  2,
				UnitPrice: mustPrice(t, "800"),
			}),
		}
		p, err := domainpurchase.Reconstruct(purchaseID, domainpurchase.Attributes{
			Code:           "cancel-uc-code",
			UserID:         owner,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "cancel_uc_status"),
			StatusCode:     status.Code(),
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

	// newUC は、指定 mock を注入した usecase を生成するローカルヘルパーです。
	newUC := func(
		t *testing.T,
		repo *mock_purchase.MockRepository,
		productRepo *mock_product.MockRepository,
		emit *mock_outbox.MockEmitUsecase,
	) *usecase {
		t.Helper()
		return &usecase{
			tracer: observability.NewNoopTracerFactory(t).Usecase(),
			txm:    testkit.NewMockTransactionManager(t),
			repo:   repo, productRepo: productRepo, emit: emit,
			clock: clocktestkit.NewMockClock(t, time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)),
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロック→所有権検証→キャンセル→在庫復元→emit→再読込を経てキャンセルビューを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			clk := mock_clock.NewMockClock(ctrl)
			gomock.InOrder(
				repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusUnprocessed), nil),
				clk.EXPECT().Now().Return(time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)),
			)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			var written *time.Time
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, p *domainpurchase.Purchase) error {
					written = p.CanceledAt()
					return nil
				},
			)
			var emitted outbox.EmitInput
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in outbox.EmitInput) (uuid.UUID, error) {
					emitted = in
					return uuid.UUID{}, nil
				},
			)

			canceledAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
			detail := &domainpurchase.Detail{
				ID:             purchaseID,
				Code:           "cancel-uc-code",
				UserID:         userID,
				StatusID:       uuidtestkit.NewTestFromSalt(t, "cancel_uc_canceled_status"),
				StatusCode:     domainpurchase.StatusCanceled.Code(),
				StatusName:     "キャンセル",
				SubtotalAmount: 160000,
				TaxAmount:      16000,
				ShippingFee:    500,
				TotalAmount:    176500,
				Details: []domainpurchase.PurchaseDetail{
					domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "cancel_uc_d1"), domainpurchase.PurchaseDetailAttributes{
						ProductID: uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"),
						Quantity:  2,
						UnitPrice: mustPrice(t, "800"),
					}),
				},
				OrderedAt:  time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
				CanceledAt: &canceledAt,
			}
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(detail, nil)

			u := newUC(t, repo, productRepo, emit)
			u.clock = clk
			view, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.NoError(t, err)
			assert.Equal(t, detail.StatusID, view.StatusID)
			assert.Equal(t, "キャンセル", view.StatusName)
			require.NotNil(t, view.CanceledAt)
			assert.Equal(t, canceledAt, *view.CanceledAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, &canceledAt, written)

			var payload struct {
				CanceledAt string `json:"canceledAt"`
			}
			require.NoError(t, json.Unmarshal(emitted.Payload, &payload))
			assert.Equal(t, canceledAt.Format(time.RFC3339Nano), payload.CanceledAt)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("他人の購入の場合、ErrNotFoundを返し在庫復元を行わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			otherOwner := uuidtestkit.NewTestFromSalt(t, "cancel_uc_other")
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, otherOwner, domainpurchase.StatusUnprocessed), nil)

			u := newUC(t, repo, productRepo, emit)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("不正遷移（完了）の場合、ErrCancelNotAllowedを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusCompleted), nil)

			u := newUC(t, repo, productRepo, emit)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, domainpurchase.ErrCancelNotAllowed)
		})

		t.Run("LockPurchaseが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(nil, apperror.ErrUnavailable)

			u := newUC(t, repo, productRepo, emit)
			u.clock = mock_clock.NewMockClock(ctrl)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("戻すと在庫の上限を超える場合、検証エラーではなく競合として伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusUnprocessed), nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), math.MaxInt32), nil)

			_, err := newUC(t, repo, productRepo, mock_outbox.NewMockEmitUsecase(ctrl)).
				CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})

			require.ErrorIs(t, err, ErrStockNotRestorable)
			require.ErrorIs(t, err, apperror.ErrConflict)
			require.NotErrorIs(t, err, apperror.ErrValidation)
		})

		t.Run("CancelPurchase書き込みが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusUnprocessed), nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).Return(apperror.ErrConflict)

			u := newUC(t, repo, productRepo, emit)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("outbox発行が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusUnprocessed), nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, apperror.ErrInternal)

			u := newUC(t, repo, productRepo, emit)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("再読込が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockable(t, userID, domainpurchase.StatusUnprocessed), nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(nil, apperror.ErrNotFound)

			u := newUC(t, repo, productRepo, emit)
			_, err := u.CancelPurchase(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

func Test_usecase_cancelPurchaseInTx(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "cancel_uc_user")
	purchaseID := uuidtestkit.NewTestFromSalt(t, "cancel_uc_id")
	purchaseCode := "cancel-uc-code"
	// expiresAt は、newRedemptionCoupon が作るクーポンの有効期限です。
	expiresAt := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	cancelAt := expiresAt.Add(-time.Microsecond)
	couponID := uuidtestkit.NewTestFromSalt(t, "cancel_uc_coupon")

	// lockableWithCoupon は、クーポンを適用した購入を生成するローカルヘルパーです。
	lockableWithCoupon := func(t *testing.T) *domainpurchase.Purchase {
		t.Helper()
		p, err := domainpurchase.Reconstruct(purchaseID, domainpurchase.Attributes{
			Code:           "cancel-uc-code",
			UserID:         userID,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "cancel_uc_status"),
			StatusCode:     domainpurchase.StatusUnprocessed.Code(),
			SubtotalAmount: 160000,
			CouponID:       &couponID,
			DiscountAmount: 16000,
			TaxAmount:      14400,
			ShippingFee:    500,
			TotalAmount:    158900,
			Details: []domainpurchase.PurchaseDetail{
				domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "cancel_uc_d1"), domainpurchase.PurchaseDetailAttributes{
					ProductID: uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"),
					Quantity:  2,
					UnitPrice: mustPrice(t, "800"),
				}),
			},
			OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		return p
	}

	newUCWithCoupon := func(
		t *testing.T,
		repo *mock_purchase.MockRepository,
		productRepo *mock_product.MockRepository,
		emit *mock_outbox.MockEmitUsecase,
		couponRepo *mock_coupon.MockRepository,
		now time.Time,
	) *usecase {
		t.Helper()

		return &usecase{
			tracer: observability.NewNoopTracerFactory(t).Usecase(),
			repo:   repo, productRepo: productRepo, emit: emit, couponRepo: couponRepo,
			clock: clocktestkit.NewMockClockOnce(t, now),
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効期限の直前なら、クーポン行を商品行より先にロックして未使用へ戻す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)

			c := newRedemptionCoupon(t, "cancel_uc_coupon", userID, domaincoupon.NewAllScope())
			require.NoError(t, c.Redeem(time.Date(2026, time.July, 24, 0, 0, 0, 0, time.UTC)))

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockableWithCoupon(t), nil)
			gomock.InOrder(
				couponRepo.EXPECT().LockByID(gomock.Any(), couponID).Return(c, nil),
				productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
					Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil),
			)
			couponRepo.EXPECT().UpdateUnused(gomock.Any(), c.ID()).Return(nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(&domainpurchase.Detail{
				ID: purchaseID, Code: "cancel-uc-code", UserID: userID,
				StatusCode: domainpurchase.StatusCanceled.Code(), StatusName: "キャンセル",
				OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			}, nil)

			u := newUCWithCoupon(t, repo, productRepo, emit, couponRepo, cancelAt)
			_, err := u.cancelPurchaseInTx(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})

			require.NoError(t, err)
			assert.False(t, c.IsUsed())
		})

		t.Run("有効期限ちょうどなら失効したクーポンを戻さず、キャンセル自体は成立する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)

			expired := newRedemptionCoupon(t, "cancel_uc_coupon", userID, domaincoupon.NewAllScope())
			require.NoError(t, expired.Redeem(time.Date(2026, time.July, 24, 0, 0, 0, 0, time.UTC)))

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockableWithCoupon(t), nil)
			couponRepo.EXPECT().LockByID(gomock.Any(), couponID).Return(expired, nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), 10), nil)
			productRepo.EXPECT().UpdateStock(gomock.Any(), gomock.Any()).Return(2, nil)
			repo.EXPECT().UpdateCancelled(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(&domainpurchase.Detail{
				ID: purchaseID, Code: "cancel-uc-code", UserID: userID,
				StatusCode: domainpurchase.StatusCanceled.Code(), StatusName: "キャンセル",
				OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			}, nil)

			u := newUCWithCoupon(t, repo, productRepo, emit, couponRepo, expiresAt)
			_, err := u.cancelPurchaseInTx(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})

			require.NoError(t, err)
			assert.True(t, expired.IsUsed())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("戻すと在庫の上限を超える場合、購入を更新せずイベントも発行しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			c := newRedemptionCoupon(t, "cancel_uc_coupon", userID, domaincoupon.NewAllScope())
			require.NoError(t, c.Redeem(time.Date(2026, time.July, 24, 0, 0, 0, 0, time.UTC)))

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockableWithCoupon(t), nil)
			couponRepo.EXPECT().LockByID(gomock.Any(), couponID).Return(c, nil)
			couponRepo.EXPECT().UpdateUnused(gomock.Any(), c.ID()).Return(nil)
			productRepo.EXPECT().LockByIDs(gomock.Any(), gomock.Any()).
				Return(lockedProducts(t, uuidtestkit.NewTestFromSalt(t, "cancel_uc_p1"), math.MaxInt32), nil)

			u := newUCWithCoupon(t, repo, productRepo, mock_outbox.NewMockEmitUsecase(ctrl), couponRepo, cancelAt)
			_, err := u.cancelPurchaseInTx(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})

			require.ErrorIs(t, err, ErrStockNotRestorable)
		})

		t.Run("クーポンの返却が失敗した場合、在庫復元へ進まない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			productRepo := mock_product.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			couponRepo := mock_coupon.NewMockRepository(ctrl)

			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(lockableWithCoupon(t), nil)
			couponRepo.EXPECT().LockByID(gomock.Any(), couponID).Return(nil, apperror.ErrNotFound)

			u := newUCWithCoupon(t, repo, productRepo, emit, couponRepo, cancelAt)
			_, err := u.cancelPurchaseInTx(context.Background(), CancelPurchaseParams{PurchaseCode: purchaseCode, UserID: userID})

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

//nolint:dupl // 支払い/キャンセルの DTO 写像テストは対称で構造の重複は不可避
func Test_toCancelPurchaseView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("詳細読み取りモデルをキャンセルビューへ写像する", func(t *testing.T) {
			t.Parallel()

			canceledAt := time.Date(2026, time.July, 25, 12, 0, 0, 0, time.UTC)
			d := &domainpurchase.Detail{
				ID:             uuidtestkit.NewTestFromSalt(t, "tcv_id"),
				Code:           "tcv-code",
				UserID:         uuidtestkit.NewTestFromSalt(t, "tcv_user"),
				StatusID:       uuidtestkit.NewTestFromSalt(t, "tcv_status"),
				StatusCode:     domainpurchase.StatusCanceled.Code(),
				StatusName:     "キャンセル",
				SubtotalAmount: 160000,
				TaxAmount:      16000,
				ShippingFee:    500,
				TotalAmount:    176500,
				Details: []domainpurchase.PurchaseDetail{
					domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "tcv_d"), domainpurchase.PurchaseDetailAttributes{
						ProductID: uuidtestkit.NewTestFromSalt(t, "tcv_p"),
						Quantity:  2,
						UnitPrice: mustPrice(t, "800"),
					}),
				},
				OrderedAt:  time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
				CanceledAt: &canceledAt,
			}

			view := toCancelPurchaseView(d)
			assert.Equal(t, d.Code, view.Code)
			assert.Equal(t, d.UserID, view.UserID)
			assert.Equal(t, d.StatusID, view.StatusID)
			assert.Equal(t, d.StatusCode, view.StatusCode)
			assert.Equal(t, "キャンセル", view.StatusName)
			assert.Equal(t, d.TotalAmount, view.TotalAmount)
			require.NotNil(t, view.CanceledAt)
			assert.Equal(t, canceledAt, *view.CanceledAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, d.Details[0].ProductID(), view.Details[0].ProductID)
			assert.True(t, d.Details[0].UnitPrice().Decimal().Equal(view.Details[0].UnitPrice))
		})

		t.Run("明細が無い場合、nil ではなく空の配列を返す", func(t *testing.T) {
			t.Parallel()

			view := toCancelPurchaseView(&domainpurchase.Detail{})

			assert.Equal(t, []PurchaseDetailView{}, view.Details)
		})
	})
}
