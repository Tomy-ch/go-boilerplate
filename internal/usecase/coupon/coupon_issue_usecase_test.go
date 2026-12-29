package coupon

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func runIssueInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// newTestRecipient は、受給者の在籍確認が返す利用者を組み立てます。
func newTestRecipient(t *testing.T, id uuid.UUID) *user.User {
	t.Helper()

	u, err := user.New(id, user.Attributes{
		FirstName:    "John",
		LastName:     "Doe",
		Email:        "john@example.com",
		Phone:        "1234567890",
		PrefectureID: uuidtestkit.NewTestFromSalt(t, "issue_prefecture"),
		City:         "Shibuya",
		Street:       "1-2-3",
		PostalCode:   "150-0001",
		CreatedAt:    testIssuedAt,
		UpdatedAt:    testIssuedAt,
	})
	require.NoError(t, err)

	return u
}

func newIssueParams(t *testing.T, recipientID uuid.UUID) IssueCouponParams {
	t.Helper()

	return IssueCouponParams{
		UserID:        recipientID,
		DiscountKind:  domaincoupon.DiscountKindFlat.Name(),
		DiscountValue: newDecimal(t, "500"),
		ScopeKind:     domaincoupon.ScopeKindAll.Name(),
		ExpiresAt:     testExpiresAt,
	}
}

func Test_usecase_IssueCoupon(t *testing.T) {
	t.Parallel()

	recipientID := uuidtestkit.NewTestFromSalt(t, "issue_recipient")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名指しした受給者へ未使用のクーポンを 1 枚発行する", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().
				Authorize(gomock.Any(), gomock.Any(), authz.ActionCouponIssue, gomock.Any()).
				Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)
			deps.couponRepo.EXPECT().
				Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, c *domaincoupon.Coupon) error {
					assert.Equal(t, recipientID, c.UserID())
					assert.Equal(t, domaincoupon.DiscountKindFlat, c.Discount().Kind())
					assert.Equal(t, domaincoupon.ScopeKindAll, c.Scope().Kind())
					assert.Nil(t, c.Scope().TargetID())
					assert.Equal(t, testExpiresAt, c.ExpiresAt())
					assert.Equal(t, testNow, c.IssuedAt())
					assert.Nil(t, c.UsedAt())

					return nil
				})

			view, err := u.IssueCoupon(t.Context(), &auth.Authn{}, newIssueParams(t, recipientID))

			require.NoError(t, err)
			assert.Equal(t, domaincoupon.DiscountKindFlat.Name(), view.DiscountKind)
			assert.Equal(t, domaincoupon.ScopeKindAll.Name(), view.ScopeKind)
			assert.Equal(t, testExpiresAt, view.ExpiresAt)
			assert.Equal(t, testNow, view.IssuedAt)
			assert.Nil(t, view.UsedAt)
			assert.False(t, view.ID.IsNil())
		})

		t.Run("定率の値引きに上限を指定した場合、上限を持つクーポンを発行し、同じ上限を返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)
			deps.couponRepo.EXPECT().
				Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, c *domaincoupon.Coupon) error {
					assert.Equal(t, ptr.To(int64(2000)), c.Discount().MaxAmount())

					return nil
				})

			params := newIssueParams(t, recipientID)
			params.DiscountKind = domaincoupon.DiscountKindRate.Name()
			params.DiscountValue = newDecimal(t, "0.15")
			params.MaxAmount = ptr.To(int64(2000))

			view, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.NoError(t, err)
			assert.Equal(t, ptr.To(int64(2000)), view.MaxAmount)
		})

		t.Run("適用範囲が商品限定のときは対象の存在を確かめてから発行する", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			targetID := uuidtestkit.NewTestFromSalt(t, "issue_target_product")

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.productRepo.EXPECT().FindByID(gomock.Any(), targetID).Return(newTestProductEntity(t, targetID), nil)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)
			deps.couponRepo.EXPECT().
				Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, c *domaincoupon.Coupon) error {
					assert.Equal(t, domaincoupon.ScopeKindProduct, c.Scope().Kind())
					require.NotNil(t, c.Scope().TargetID())
					assert.Equal(t, targetID, *c.Scope().TargetID())

					return nil
				})

			params := newIssueParams(t, recipientID)
			params.DiscountKind = domaincoupon.DiscountKindRate.Name()
			params.DiscountValue = newDecimal(t, "0.15")
			params.ScopeKind = domaincoupon.ScopeKindProduct.Name()
			params.ScopeTargetID = &targetID

			view, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.NoError(t, err)
			assert.Equal(t, domaincoupon.ScopeKindProduct.Name(), view.ScopeKind)
		})

		t.Run("受け取った日時はマイクロ秒未満を切り捨てて保存し、同じ値を返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			usableFrom := testNow.Add(1999 * time.Nanosecond)
			params := newIssueParams(t, recipientID)
			params.UsableFrom = &usableFrom
			params.ExpiresAt = testNow.Add(2001 * time.Nanosecond)

			var saved *domaincoupon.Coupon
			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)
			deps.couponRepo.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, c *domaincoupon.Coupon) error {
					saved = c

					return nil
				})

			view, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.NoError(t, err)
			require.NotNil(t, saved)
			require.NotNil(t, saved.UsableFrom())
			assert.Equal(t, testNow.Add(time.Microsecond), *saved.UsableFrom())
			assert.Equal(t, testNow.Add(2*time.Microsecond), saved.ExpiresAt())
			require.NotNil(t, view.UsableFrom)
			assert.Equal(t, testNow.Add(time.Microsecond), *view.UsableFrom)
			assert.Equal(t, testNow.Add(2*time.Microsecond), view.ExpiresAt)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可されない場合は発行せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			authn, _ := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionCouponIssue, authz.NewResource("coupon", nil)).
				Return(denied)

			actual, err := u.IssueCoupon(t.Context(), authn, newIssueParams(t, recipientID))

			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("値引きの種別が未知の場合は検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			params := newIssueParams(t, recipientID)
			params.DiscountKind = "unknown"

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidDiscountKind)
		})

		t.Run("値引きの値と上限の両方が不正な場合は値の検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			params := newIssueParams(t, recipientID)
			params.DiscountKind = domaincoupon.DiscountKindRate.Name()
			params.DiscountValue = newDecimal(t, "2")
			params.MaxAmount = ptr.To(int64(0))

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidDiscountValue)
		})

		t.Run("値引きの上限と適用範囲の両方が不正な場合は上限の検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			params := newIssueParams(t, recipientID)
			params.MaxAmount = ptr.To(int64(2000))
			params.ScopeKind = "unknown"

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidMaxAmount)
		})

		t.Run("適用範囲が全体なのに対象を指定した場合は検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			targetID := uuidtestkit.NewTestFromSalt(t, "issue_unexpected_target")
			params := newIssueParams(t, recipientID)
			params.ScopeTargetID = &targetID

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidScopeTarget)
		})

		t.Run("適用範囲の対象が存在しない場合は発行せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			targetID := uuidtestkit.NewTestFromSalt(t, "issue_missing_category")

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.categoryRepo.EXPECT().FindByID(gomock.Any(), targetID).Return(nil, apperror.ErrNotFound)

			params := newIssueParams(t, recipientID)
			params.ScopeKind = domaincoupon.ScopeKindCategory.Name()
			params.ScopeTargetID = &targetID

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("受給者が在籍しない場合は発行せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(nil, apperror.ErrNotFound)

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, newIssueParams(t, recipientID))

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("有効期限が発行日時より後でない場合は検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)

			params := newIssueParams(t, recipientID)
			params.ExpiresAt = testIssuedAt

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidExpiresAt)
		})

		t.Run("有効期限が発行日時と同じマイクロ秒に収まる場合は検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)

			params := newIssueParams(t, recipientID)
			params.ExpiresAt = testNow.Add(999 * time.Nanosecond)

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidExpiresAt)
		})

		t.Run("利用開始日時と有効期限が同じマイクロ秒に収まる場合は検証エラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)

			params := newIssueParams(t, recipientID)
			usableFrom := testExpiresAt
			params.UsableFrom = &usableFrom
			params.ExpiresAt = usableFrom.Add(999 * time.Nanosecond)

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, params)

			require.ErrorIs(t, err, domaincoupon.ErrInvalidUsableFrom)
		})

		t.Run("永続化に失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			wantErr := xerrors.New("create failed")

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runIssueInTx)
			deps.userRepo.EXPECT().FindByID(gomock.Any(), recipientID).Return(newTestRecipient(t, recipientID), nil)
			deps.couponRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(wantErr)

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, newIssueParams(t, recipientID))

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("トランザクションが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			u, deps := newTestUsecase(t)
			wantErr := xerrors.New("tx failed")

			deps.authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			deps.clock.EXPECT().Now().Return(testNow)
			deps.txm.EXPECT().Do(gomock.Any(), gomock.Any()).Return(wantErr)

			_, err := u.IssueCoupon(t.Context(), &auth.Authn{}, newIssueParams(t, recipientID))

			require.ErrorIs(t, err, wantErr)
		})
	})
}
