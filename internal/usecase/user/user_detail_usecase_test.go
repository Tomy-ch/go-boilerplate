package user

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/prefecture"
	mock_prefecture "go-boilerplate/internal/domain/prefecture/mock"
	"go-boilerplate/internal/domain/purchase"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	"go-boilerplate/internal/domain/user"
	mock_user "go-boilerplate/internal/domain/user/mock"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/internal/usecase/user/event"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var errDenied = xerrors.Wrap(authz.ErrForbidden, "denied")

type txMarkKey struct{}

// newAllowAuthorizer は、Authorize が常に許可（nil）を返す Authorizer モックを返します。
func newAllowAuthorizer(ctrl *gomock.Controller) *mock_authz.MockAuthorizer {
	a := mock_authz.NewMockAuthorizer(ctrl)
	a.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
	return a
}

// newDenyAuthorizer は、authn による利用者 id への action を errDenied で拒否する Authorizer モックを返します。
func newDenyAuthorizer(
	ctrl *gomock.Controller, authn *authbd.Authn, action authz.Action, id *uuid.UUID,
) *mock_authz.MockAuthorizer {
	a := mock_authz.NewMockAuthorizer(ctrl)
	a.EXPECT().Authorize(gomock.Any(), authn, action, authz.NewResource("user", id)).Return(errDenied)
	return a
}

// newTestAuthn は、テスト用の認証主体（Authn）を返します。
func newTestAuthn(t *testing.T) *authbd.Authn {
	t.Helper()
	callerID := uuidtestkit.NewTestFromSalt(t, "caller")
	authn, err := authbd.New(callerID.String(), authbd.IssuerMock, nil, nil)
	require.NoError(t, err)
	resolved, err := authn.WithUserID(callerID)
	require.NoError(t, err)
	return resolved
}

func newActiveUser(t *testing.T, id, prefID uuid.UUID, ts time.Time) *user.User {
	t.Helper()
	u, err := user.New(id, user.Attributes{
		FirstName:    "John",
		LastName:     "Doe",
		Email:        "john@example.com",
		Phone:        "1234567890",
		PrefectureID: prefID,
		City:         "Shibuya",
		Street:       "1-2-3",
		Building:     new("Building A"),
		PostalCode:   "150-0001",
		CreatedAt:    ts,
		UpdatedAt:    ts,
	})
	require.NoError(t, err)
	return u
}

// newMarkedTxManager は、fn へ印を付けた ctx を渡す Manager モックと、その ctx にだけ一致する Matcher を返します。
func newMarkedTxManager(ctrl *gomock.Controller) (*mock_tx.MockManager, gomock.Matcher) {
	m := mock_tx.NewMockManager(ctrl)
	m.EXPECT().Do(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
		func(ctx context.Context, fn func(ctx context.Context) error) error {
			return fn(context.WithValue(ctx, txMarkKey{}, true))
		},
	)
	return m, gomock.Cond(func(ctx context.Context) bool { return ctx.Value(txMarkKey{}) != nil })
}

func profileOf(u *user.User) user.Profile {
	return user.Profile{
		FirstName:    u.FirstName(),
		LastName:     u.LastName(),
		Email:        u.Email(),
		Phone:        u.Phone(),
		PrefectureID: u.PrefectureID(),
		City:         u.City(),
		Street:       u.Street(),
		Building:     u.Building(),
		PostalCode:   u.PostalCode(),
	}
}

func newUpdateDTO(prefName string) *UpdateProfileParams {
	return &UpdateProfileParams{
		FirstName: "Jane", LastName: "Smith", Email: "jane@example.com", Phone: "0987654321",
		PostalCode: "200-0002", PrefectureName: prefName, City: "Minato", Street: "4-5-6",
		Building: new("Tower"),
	}
}

func Test_usecase_GetUser(t *testing.T) {
	t.Parallel()

	authn := newTestAuthn(t)
	ctx := context.Background()
	lt := observability.NewMockUsecaseLayerTracer(t)
	now := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	id := uuidtestkit.NewTestFromSalt(t, "user")
	prefID := uuidtestkit.NewTestFromSalt(t, "prefecture")

	pft, err := prefecture.New(prefID, "Tokyo", 13)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ユーザーと都道府県名が取得できる", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)

			userRepo := mock_user.NewMockRepository(ctrl)
			userRepo.EXPECT().FindByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(pft, nil)

			uc := &usecase{tracer: lt, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo, pftRepo: pftRepo}
			got, err := uc.GetUser(ctx, authn, id)
			require.NoError(t, err)
			assert.Equal(t, "Tokyo", got.PrefectureName)
			assert.Equal(t, "john@example.com", got.Email)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可が拒否される場合_ErrForbidden", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			// 認可で弾かれるため repository は呼ばれない。
			userRepo := mock_user.NewMockRepository(ctrl)

			uc := &usecase{tracer: lt, authorizer: newDenyAuthorizer(ctrl, authn, authz.ActionUserGet, &id), userRepo: userRepo}
			actual, err := uc.GetUser(ctx, authn, id)
			require.ErrorIs(t, err, errDenied)
			assert.Empty(t, actual)
		})

		t.Run("ユーザー取得でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.Wrap(apperror.ErrNotFound, "user")

			userRepo := mock_user.NewMockRepository(ctrl)
			userRepo.EXPECT().FindByID(gomock.Any(), id).Return(nil, expectedErr)

			uc := &usecase{tracer: lt, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo}
			_, err := uc.GetUser(ctx, authn, id)
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("都道府県取得でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("prefecture not found")
			u := newActiveUser(t, id, prefID, now)

			userRepo := mock_user.NewMockRepository(ctrl)
			userRepo.EXPECT().FindByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(nil, expectedErr)

			uc := &usecase{tracer: lt, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo, pftRepo: pftRepo}
			_, err := uc.GetUser(ctx, authn, id)
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("ユーザーの都道府県が NotFound の場合は参照整合性破れとして ErrInternal", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)

			userRepo := mock_user.NewMockRepository(ctrl)
			userRepo.EXPECT().FindByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(nil, apperror.ErrNotFound)

			uc := &usecase{tracer: lt, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo, pftRepo: pftRepo}
			_, err := uc.GetUser(ctx, authn, id)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_usecase_UpdateUser(t *testing.T) {
	t.Parallel()

	authn := newTestAuthn(t)
	ctx := context.Background()
	lt := observability.NewMockUsecaseLayerTracer(t)
	txm := testkit.NewMockTransactionManager(t)
	now := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	id := uuidtestkit.NewTestFromSalt(t, "user")
	prefID := uuidtestkit.NewTestFromSalt(t, "prefecture")
	prefName := "Tokyo"

	pft, err := prefecture.New(prefID, prefName, 13)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全更新が成功する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.AssignableToTypeOf(u)).Return(nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), prefName).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			got, err := uc.UpdateUser(ctx, authn, id, newUpdateDTO(prefName))
			require.NoError(t, err)
			assert.Equal(t, "Jane", got.FirstName)
			assert.Equal(t, prefName, got.PrefectureName)
		})

		t.Run("ユーザー行をロックした後の時刻で更新する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, uuidtestkit.NewTestFromSalt(t, "previous-prefecture"), now)
			lockedAt := now.Add(time.Minute)
			dto := newUpdateDTO(prefName)
			dto.Building = nil
			expected := user.Profile{
				FirstName:    dto.FirstName,
				LastName:     dto.LastName,
				Email:        dto.Email,
				Phone:        dto.Phone,
				PrefectureID: prefID,
				City:         dto.City,
				Street:       dto.Street,
				Building:     nil,
				PostalCode:   dto.PostalCode,
			}

			markedTx, inTx := newMarkedTxManager(ctrl)
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			var saved user.User
			gomock.InOrder(
				userLock.EXPECT().LockByID(inTx, id).Return(u, nil),
				clock.EXPECT().Now().Return(lockedAt),
				userRepo.EXPECT().Update(inTx, u).DoAndReturn(func(_ context.Context, updated *user.User) error {
					saved = *updated
					return nil
				}),
			)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(inTx, prefName).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: markedTx, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUser(ctx, authn, id, dto)
			require.NoError(t, err)
			assert.Equal(t, lockedAt, saved.UpdatedAt())
			assert.Equal(t, expected, profileOf(&saved))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ユーザーが存在しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.Wrap(apperror.ErrNotFound, "user")
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(nil, expectedErr)

			uc := &usecase{tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo, userLock: userLock}
			_, err := uc.UpdateUser(ctx, authn, id, newUpdateDTO(prefName))
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("認可が拒否される場合_ErrForbidden", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)

			uc := &usecase{tracer: lt, txm: txm, authorizer: newDenyAuthorizer(ctrl, authn, authz.ActionUserUpdate, &id), userRepo: userRepo}
			actual, err := uc.UpdateUser(ctx, authn, id, newUpdateDTO(prefName))
			require.ErrorIs(t, err, errDenied)
			assert.Empty(t, actual)
		})

		t.Run("都道府県解決でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("prefecture not found")
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), prefName).Return(nil, expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUser(ctx, authn, id, newUpdateDTO(prefName))
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("プロフィール検証エラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), prefName).Return(pft, nil)

			dto := newUpdateDTO(prefName)
			dto.FirstName = "" // UpdateProfile の検証で失敗させる

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUser(ctx, authn, id, dto)
			require.ErrorIs(t, err, user.ErrInvalidFirstName)
		})

		t.Run("永続化エラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("update failed")
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(expectedErr)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), prefName).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUser(ctx, authn, id, newUpdateDTO(prefName))
			require.ErrorIs(t, err, expectedErr)
		})
	})
}

func Test_usecase_UpdateUserPartially(t *testing.T) {
	t.Parallel()

	authn := newTestAuthn(t)
	ctx := context.Background()
	lt := observability.NewMockUsecaseLayerTracer(t)
	txm := testkit.NewMockTransactionManager(t)
	now := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	id := uuidtestkit.NewTestFromSalt(t, "user")
	prefID := uuidtestkit.NewTestFromSalt(t, "prefecture")

	pft, err := prefecture.New(prefID, "Osaka", 27)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("都道府県指定ありの部分更新", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, uuidtestkit.NewTestFromSalt(t, "previous-prefecture"), now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			var savedPrefectureID uuid.UUID
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, updated *user.User) error {
				savedPrefectureID = updated.PrefectureID()
				return nil
			})
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), "Osaka").Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			dto := &PatchParamsDTO{FirstName: new("Patched"), PrefectureName: new("Osaka"), Building: new("NewTower")}
			got, err := uc.UpdateUserPartially(ctx, authn, id, dto)
			require.NoError(t, err)
			assert.Equal(t, "Patched", got.FirstName)
			assert.Equal(t, "Osaka", got.PrefectureName)
			assert.Equal(t, prefID, savedPrefectureID)
			assert.Equal(t, "NewTower", *got.Building)
		})

		t.Run("都道府県指定なしは現在値を据え置く", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			dto := &PatchParamsDTO{LastName: new("OnlyLast")}
			got, err := uc.UpdateUserPartially(ctx, authn, id, dto)
			require.NoError(t, err)
			assert.Equal(t, "OnlyLast", got.LastName)
		})

		t.Run("ユーザー行をロックした後の時刻で、指定した項目だけを更新する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)
			lockedAt := now.Add(time.Minute)
			expected := profileOf(u)
			expected.LastName = "OnlyLast"

			markedTx, inTx := newMarkedTxManager(ctrl)
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			var saved user.User
			gomock.InOrder(
				userLock.EXPECT().LockByID(inTx, id).Return(u, nil),
				clock.EXPECT().Now().Return(lockedAt),
				userRepo.EXPECT().Update(inTx, u).DoAndReturn(func(_ context.Context, updated *user.User) error {
					saved = *updated
					return nil
				}),
			)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(inTx, prefID).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: markedTx, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{LastName: new("OnlyLast")})
			require.NoError(t, err)
			assert.Equal(t, lockedAt, saved.UpdatedAt())
			assert.Equal(t, expected, profileOf(&saved))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ユーザーが存在しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.Wrap(apperror.ErrNotFound, "user")
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(nil, expectedErr)

			uc := &usecase{tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl), userRepo: userRepo, userLock: userLock}
			_, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{FirstName: new("X")})
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("認可が拒否される場合_ErrForbidden", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)

			uc := &usecase{tracer: lt, txm: txm, authorizer: newDenyAuthorizer(ctrl, authn, authz.ActionUserUpdate, &id), userRepo: userRepo}
			actual, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{FirstName: new("X")})
			require.ErrorIs(t, err, errDenied)
			assert.Empty(t, actual)
		})

		t.Run("都道府県解決でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("prefecture not found")
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByName(gomock.Any(), "Unknown").Return(nil, expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{PrefectureName: new("Unknown")})
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("指定なしで現在の都道府県が NotFound の場合は ErrInternal", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(nil, apperror.ErrNotFound)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{FirstName: new("X")})
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("指定なしで現在の都道府県取得が汎用エラーの場合は伝播", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("db error")
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(nil, expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{FirstName: new("X")})
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("プロフィール検証エラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(pft, nil)

			dto := &PatchParamsDTO{FirstName: new("")}

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			_, err := uc.UpdateUserPartially(ctx, authn, id, dto)
			require.ErrorIs(t, err, user.ErrInvalidFirstName)
		})

		t.Run("永続化エラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := xerrors.New("update failed")
			u := newActiveUser(t, id, prefID, now)
			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(expectedErr)
			pftRepo := mock_prefecture.NewMockRepository(ctrl)
			pftRepo.EXPECT().FindByID(gomock.Any(), prefID).Return(pft, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: newAllowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, pftRepo: pftRepo,
			}
			got, err := uc.UpdateUserPartially(ctx, authn, id, &PatchParamsDTO{FirstName: new("X")})
			require.ErrorIs(t, err, expectedErr)
			assert.Empty(t, got)
		})
	})
}

func Test_usecase_DeleteUser(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	lt := observability.NewMockUsecaseLayerTracer(t)
	txm := testkit.NewMockTransactionManager(t)
	now := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	id := uuidtestkit.NewTestFromSalt(t, "user")
	prefID := uuidtestkit.NewTestFromSalt(t, "prefecture")
	authn, err := authbd.New(id.String(), authbd.IssuerMock, nil, nil)
	require.NoError(t, err)

	allowAuthorizer := func(ctrl *gomock.Controller) *mock_authz.MockAuthorizer {
		a := mock_authz.NewMockAuthorizer(ctrl)
		a.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		return a
	}

	noInProgressPurchase := func(ctrl *gomock.Controller) *mock_purchase.MockRepository {
		r := mock_purchase.NewMockRepository(ctrl)
		r.EXPECT().FindStatusesByUserID(gomock.Any(), id).
			Return([]purchase.Status{purchase.StatusCompleted}, nil)
		return r
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("論理削除と退会イベントの発行が単一トランザクションで完了する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

			var emitted outbox.EmitInput
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in outbox.EmitInput) (uuid.UUID, error) {
					emitted = in
					return uuid.UUID{}, nil
				},
			)

			singleTx := mock_tx.NewMockManager(ctrl)
			singleTx.EXPECT().Do(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
				func(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) },
			)

			uc := &usecase{
				tracer: lt, txm: singleTx, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: noInProgressPurchase(ctrl), emit: emit,
			}
			require.NoError(t, uc.DeleteUser(ctx, authn, id))

			assert.Equal(t, "user", emitted.AggregateType)
			assert.Equal(t, id.String(), emitted.AggregateID)
			assert.Equal(t, event.TypeWithdrawn, emitted.EventType)

			var payload struct {
				UserID    string `json:"userId"`
				DeletedAt string `json:"deletedAt"`
			}
			require.NoError(t, json.Unmarshal(emitted.Payload, &payload))
			assert.Equal(t, id.String(), payload.UserID)
			assert.Equal(t, now.Format(time.RFC3339Nano), payload.DeletedAt)
		})

		t.Run("ユーザー行をロックした後に進行中購入を判定し、ロック後の時刻で退会させる", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			u := newActiveUser(t, id, prefID, now)
			lockedAt := now.Add(time.Minute)

			markedTx, inTx := newMarkedTxManager(ctrl)
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock := mock_user.NewMockLockRepository(ctrl)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			locked := userLock.EXPECT().LockByID(inTx, id).Return(u, nil)
			nowCall := clock.EXPECT().Now().Return(lockedAt).After(locked)
			judged := purchaseRepo.EXPECT().FindStatusesByUserID(inTx, id).Return(nil, nil).After(locked)
			var savedDeletedAt *time.Time
			updated := userRepo.EXPECT().Update(inTx, u).DoAndReturn(func(_ context.Context, withdrawn *user.User) error {
				savedDeletedAt = withdrawn.DeletedAt()
				return nil
			}).After(nowCall).After(judged)
			emit.EXPECT().Emit(inTx, gomock.Any()).Return(uuid.UUID{}, nil).After(updated)

			uc := &usecase{
				tracer: lt, txm: markedTx, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: purchaseRepo, emit: emit,
			}
			require.NoError(t, uc.DeleteUser(ctx, authn, id))
			require.NotNil(t, savedDeletedAt)
			assert.Equal(t, lockedAt, *savedDeletedAt)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可が拒否される場合_ErrForbidden", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)

			uc := &usecase{
				tracer: lt, txm: txm, authorizer: newDenyAuthorizer(ctrl, authn, authz.ActionUserDelete, &id), userRepo: userRepo,
			}
			err := uc.DeleteUser(ctx, authn, id)
			require.ErrorIs(t, err, errDenied)
		})

		t.Run("進行中の購入が残っている場合_ErrConflict", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			purchaseRepo.EXPECT().FindStatusesByUserID(gomock.Any(), id).
				Return([]purchase.Status{purchase.StatusUnprocessed}, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: purchaseRepo, emit: mock_outbox.NewMockEmitUsecase(ctrl),
			}
			err := uc.DeleteUser(ctx, authn, id)
			require.ErrorIs(t, err, apperror.ErrConflict)
			assert.Nil(t, u.DeletedAt())
		})

		t.Run("進行中の購入の確認でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			expectedErr := xerrors.New("purchase lookup failed")
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			purchaseRepo.EXPECT().FindStatusesByUserID(gomock.Any(), id).Return(nil, expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: purchaseRepo, emit: mock_outbox.NewMockEmitUsecase(ctrl),
			}
			require.ErrorIs(t, uc.DeleteUser(ctx, authn, id), expectedErr)
		})

		t.Run("トランザクションの実行に失敗した場合、エラーが伝播される", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			expectedErr := testkit.ExpectedDBError()

			clock := mock_clock.NewMockClock(ctrl)
			failingTx := mock_tx.NewMockManager(ctrl)
			failingTx.EXPECT().Do(gomock.Any(), gomock.Any()).Return(expectedErr)

			uc := &usecase{tracer: lt, txm: failingTx, clock: clock, authorizer: allowAuthorizer(ctrl)}
			require.ErrorIs(t, uc.DeleteUser(ctx, authn, id), expectedErr)
		})

		t.Run("論理削除の永続化でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			expectedErr := xerrors.New("update failed")
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: noInProgressPurchase(ctrl), emit: mock_outbox.NewMockEmitUsecase(ctrl),
			}
			require.ErrorIs(t, uc.DeleteUser(ctx, authn, id), expectedErr)
		})

		t.Run("退会イベントの発行でエラー", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			expectedErr := xerrors.New("emit failed")
			u := newActiveUser(t, id, prefID, now)

			clock := clocktest.NewMockClockOnce(t, now)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(u, nil)
			userRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, expectedErr)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: noInProgressPurchase(ctrl), emit: emit,
			}
			require.ErrorIs(t, uc.DeleteUser(ctx, authn, id), expectedErr)
		})

		t.Run("authnがnilの場合_ErrUnauthenticated", func(t *testing.T) {
			t.Parallel()
			uc := &usecase{tracer: lt, txm: txm}
			err := uc.DeleteUser(ctx, nil, id)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})

		t.Run("対象ユーザーが存在しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			expectedErr := xerrors.Wrap(apperror.ErrNotFound, "user")
			clock := mock_clock.NewMockClock(ctrl)
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(nil, expectedErr)

			uc := &usecase{tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl), userRepo: userRepo, userLock: userLock}
			err := uc.DeleteUser(ctx, authn, id)
			require.ErrorIs(t, err, expectedErr)
		})

		t.Run("既に削除済みの場合_ErrAlreadyDeleted", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			userLock := mock_user.NewMockLockRepository(ctrl)
			deletedUser, err := user.New(id, user.Attributes{
				FirstName:    "John",
				LastName:     "Doe",
				Email:        "john@example.com",
				Phone:        "1234567890",
				PrefectureID: prefID,
				City:         "Shibuya",
				Street:       "1-2-3",
				Building:     new("Building A"),
				PostalCode:   "150-0001",
				CreatedAt:    now,
				UpdatedAt:    now,
				DeletedAt:    new(now),
			})
			require.NoError(t, err)

			clock := clocktest.NewMockClockOnce(t, now.Add(time.Hour))
			userRepo := mock_user.NewMockRepository(ctrl)
			userLock.EXPECT().LockByID(gomock.Any(), id).Return(deletedUser, nil)

			uc := &usecase{
				tracer: lt, txm: txm, clock: clock, authorizer: allowAuthorizer(ctrl),
				userRepo: userRepo, userLock: userLock, purchaseRepo: noInProgressPurchase(ctrl), emit: mock_outbox.NewMockEmitUsecase(ctrl),
			}
			err = uc.DeleteUser(ctx, authn, id)
			require.ErrorIs(t, err, user.ErrAlreadyDeleted)
		})
	})
}
