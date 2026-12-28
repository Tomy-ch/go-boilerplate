package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_notHeldError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("detailsにcouponIdを載せた422の族を返す", func(t *testing.T) {
			t.Parallel()

			err := notHeldError()

			require.ErrorIs(t, err, domaincoupon.ErrNotHeld)
			require.ErrorIs(t, err, apperror.ErrValidation)

			meta, ok := apperror.MetaFrom(err)
			require.True(t, ok)
			assert.Equal(t, []string{domaincoupon.FieldCouponID}, meta.Details())
		})
	})
}

// newCouponUsecase は、クーポン Repository だけを差し替えた usecase を返します。
func newCouponUsecase(t *testing.T, couponRepo *mock_coupon.MockRepository) *usecase {
	t.Helper()

	return &usecase{
		tracer:     observability.NewNoopTracerFactory(t).Usecase(),
		couponRepo: couponRepo,
	}
}

func Test_usecase_restoreCoupon(t *testing.T) {
	t.Parallel()

	usedAt := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)
	userID := uuidtestkit.NewTestFromSalt(t, "restore_uc_user")

	// redeemed は、有効期限（2026-10-01）内に引き換えた使用済みクーポンを返します。
	redeemed := func(t *testing.T, salt string) *domaincoupon.Coupon {
		t.Helper()
		c := newRedemptionCoupon(t, salt, userID, domaincoupon.NewAllScope())
		require.NoError(t, c.Redeem(usedAt))

		return c
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定が無い場合はリポジトリを引かない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			u := newCouponUsecase(t, mock_coupon.NewMockRepository(ctrl))

			require.NoError(t, u.restoreCoupon(context.Background(), nil, usedAt))
		})

		t.Run("有効期限内の使用済みクーポンを未使用へ戻す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			c := redeemed(t, "restore_uc_valid")
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)
			couponRepo.EXPECT().UpdateUnused(gomock.Any(), c.ID()).Return(nil)

			id := c.ID()
			require.NoError(t, newCouponUsecase(t, couponRepo).restoreCoupon(context.Background(), &id, usedAt.Add(time.Hour)))
			assert.False(t, c.IsUsed())
		})

		t.Run("失効している場合はロックするが書き込まない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			c := redeemed(t, "restore_uc_expired")
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			id := c.ID()
			expiredAt := time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC)

			require.NoError(t, newCouponUsecase(t, couponRepo).restoreCoupon(context.Background(), &id, expiredAt))
			assert.True(t, c.IsUsed())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックの失敗を伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			id := uuidtestkit.NewTestFromSalt(t, "restore_uc_lock_fail")
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			couponRepo.EXPECT().LockByID(gomock.Any(), id).Return(nil, apperror.ErrNotFound)

			err := newCouponUsecase(t, couponRepo).restoreCoupon(context.Background(), &id, usedAt)

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("未使用のクーポンはErrNotUsedを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			c := newRedemptionCoupon(t, "restore_uc_not_used", userID, domaincoupon.NewAllScope())
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			id := c.ID()
			err := newCouponUsecase(t, couponRepo).restoreCoupon(context.Background(), &id, usedAt)

			require.ErrorIs(t, err, domaincoupon.ErrNotUsed)
		})

		t.Run("書き込みの失敗を伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			c := redeemed(t, "restore_uc_write_fail")
			couponRepo := mock_coupon.NewMockRepository(ctrl)
			couponRepo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)
			couponRepo.EXPECT().UpdateUnused(gomock.Any(), c.ID()).Return(domaincoupon.ErrNotUsed)

			id := c.ID()
			err := newCouponUsecase(t, couponRepo).restoreCoupon(context.Background(), &id, usedAt.Add(time.Hour))

			require.ErrorIs(t, err, domaincoupon.ErrNotUsed)
		})
	})
}

func Test_usecase_redeemRequestedCoupon(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定が無い場合はリポジトリを引かずnilを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			u := newCouponUsecase(t, mock_coupon.NewMockRepository(ctrl))

			got, err := u.redeemRequestedCoupon(context.Background(), CreatePurchaseParams{}, now)

			require.NoError(t, err)
			assert.Nil(t, got)
		})

		t.Run("指定がある場合は引き換えて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			userID := uuidtestkit.NewTestFromSalt(t, "req_user")
			c := newRedemptionCoupon(t, "req_coupon", userID, domaincoupon.NewAllScope())
			repo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			u := newCouponUsecase(t, repo)
			got, err := u.redeemRequestedCoupon(
				context.Background(), CreatePurchaseParams{UserID: userID, CouponID: ptr.To(c.ID())}, now,
			)

			require.NoError(t, err)
			require.NotNil(t, got)
			assert.True(t, got.IsUsed())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定があるが引き換えに失敗した場合、エラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			couponID := uuidtestkit.NewTestFromSalt(t, "req_missing_coupon")
			repo.EXPECT().LockByID(gomock.Any(), couponID).Return(nil, apperror.ErrNotFound)

			u := newCouponUsecase(t, repo)
			got, err := u.redeemRequestedCoupon(
				context.Background(),
				CreatePurchaseParams{
					UserID:   uuidtestkit.NewTestFromSalt(t, "req_missing_user"),
					CouponID: ptr.To(couponID),
				},
				now,
			)

			require.ErrorIs(t, err, domaincoupon.ErrNotHeld)
			assert.Nil(t, got)
		})
	})
}

func Test_usecase_redeemCoupon(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保有する未使用のクーポンを使用済みにして返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			userID := uuidtestkit.NewTestFromSalt(t, "redeem_user")
			c := newRedemptionCoupon(t, "redeem_coupon", userID, domaincoupon.NewAllScope())
			repo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			got, err := newCouponUsecase(t, repo).redeemCoupon(context.Background(), c.ID(), userID, now)

			require.NoError(t, err)
			require.NotNil(t, got.UsedAt())
			assert.Equal(t, now, *got.UsedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない場合、保有していない扱いの422を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			repo.EXPECT().LockByID(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrNotFound)

			_, err := newCouponUsecase(t, repo).redeemCoupon(
				context.Background(), uuidtestkit.NewTestFromSalt(t, "absent"), uuid.UUID{}, now,
			)

			require.ErrorIs(t, err, domaincoupon.ErrNotHeld)
		})

		t.Run("他人のクーポンの場合、存在しない場合と同じ422を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			owner := uuidtestkit.NewTestFromSalt(t, "other_owner")
			c := newRedemptionCoupon(t, "other_coupon", owner, domaincoupon.NewAllScope())
			repo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			_, err := newCouponUsecase(t, repo).redeemCoupon(
				context.Background(), c.ID(), uuidtestkit.NewTestFromSalt(t, "stranger"), now,
			)

			require.ErrorIs(t, err, domaincoupon.ErrNotHeld)
			assert.False(t, c.IsUsed())
		})

		t.Run("使用済みの場合、detailsにcouponIdを載せて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			userID := uuidtestkit.NewTestFromSalt(t, "used_user")
			c := newRedemptionCoupon(t, "used_coupon", userID, domaincoupon.NewAllScope())
			require.NoError(t, c.Redeem(now))
			repo.EXPECT().LockByID(gomock.Any(), c.ID()).Return(c, nil)

			_, err := newCouponUsecase(t, repo).redeemCoupon(context.Background(), c.ID(), userID, now)

			require.ErrorIs(t, err, domaincoupon.ErrAlreadyUsed)
			meta, ok := apperror.MetaFrom(err)
			require.True(t, ok)
			assert.Equal(t, []string{domaincoupon.FieldCouponID}, meta.Details())
		})

		t.Run("リポジトリの失敗はそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			repo.EXPECT().LockByID(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrCanceled)

			_, err := newCouponUsecase(t, repo).redeemCoupon(
				context.Background(), uuidtestkit.NewTestFromSalt(t, "err"), uuid.UUID{}, now,
			)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_usecase_markCouponUsed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クーポンが無い場合はリポジトリを呼ばない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			u := newCouponUsecase(t, mock_coupon.NewMockRepository(ctrl))

			require.NoError(t, u.markCouponUsed(context.Background(), nil, now))
		})

		t.Run("クーポンがある場合は使用済みへ更新する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			c := newRedemptionCoupon(t, "mark_coupon", uuidtestkit.NewTestFromSalt(t, "mark_user"), domaincoupon.NewAllScope())
			repo.EXPECT().UpdateUsed(gomock.Any(), c.ID(), now).Return(nil)

			require.NoError(t, newCouponUsecase(t, repo).markCouponUsed(context.Background(), c, now))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("競合をそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_coupon.NewMockRepository(ctrl)
			c := newRedemptionCoupon(t, "conflict_coupon", uuidtestkit.NewTestFromSalt(t, "conflict_user"), domaincoupon.NewAllScope())
			repo.EXPECT().UpdateUsed(gomock.Any(), c.ID(), now).Return(domaincoupon.ErrUsedConcurrently)

			err := newCouponUsecase(t, repo).markCouponUsed(context.Background(), c, now)

			require.ErrorIs(t, err, apperror.ErrConflict)
		})
	})
}
