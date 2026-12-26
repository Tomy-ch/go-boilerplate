package registration

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNew(t *testing.T) {
	t.Parallel()

	resolver := authmock.NewMockIdentityResolver(gomock.NewController(t))
	created, ok := New(resolver, observability.NewNoopTracerFactory(t)).(*usecase)
	require.True(t, ok)
	assert.Same(t, resolver, created.resolver)
	assert.NotNil(t, created.tracer)
}

func Test_usecase_GetStatus(t *testing.T) {
	t.Parallel()

	principal, err := auth.New("subject", "https://issuer.example", nil, nil)
	require.NoError(t, err)
	active, err := principal.WithUserID(uuidtestkit.NewTestFromSalt(t, "registration"))
	require.NoError(t, err)

	check := func(t *testing.T, resolved *auth.Authn, lookupErr error, want Status, wantErr error) {
		t.Helper()

		resolver := authmock.NewMockIdentityResolver(gomock.NewController(t))
		resolver.EXPECT().Resolve(gomock.Any(), principal).Return(resolved, lookupErr)
		uc := New(resolver, observability.NewNoopTracerFactory(t))
		got, err := uc.GetStatus(t.Context(), principal)
		require.ErrorIs(t, err, wantErr)
		assert.Equal(t, want, got)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な内部ユーザーが存在すれば登録済みを返す", func(t *testing.T) {
			t.Parallel()
			check(t, active, nil, Registered, nil)
		})
		t.Run("本人のアイデンティティが存在しなければ登録可能を返す", func(t *testing.T) {
			t.Parallel()
			check(t, nil, auth.ErrIdentityNotFound, Eligible, nil)
		})
		t.Run("論理削除済みの利用者には利用不可を返す", func(t *testing.T) {
			t.Parallel()
			check(t, nil, auth.ErrUserUnavailable, Unavailable, nil)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("汎用の不在エラーは登録可能に変換しない", func(t *testing.T) {
			t.Parallel()
			check(t, nil, apperror.ErrNotFound, "", apperror.ErrInternal)
		})
		t.Run("ゼロ値の内部ユーザーIDは判定不能になる", func(t *testing.T) {
			t.Parallel()
			check(t, nil, auth.ErrUserIDZero, "", apperror.ErrInternal)
		})
		t.Run("内部ユーザーIDを持たない成功応答を拒否する", func(t *testing.T) {
			t.Parallel()
			check(t, principal, nil, "", apperror.ErrInternal)
		})
		t.Run("解決器が結果とエラーを返さなければ判定不能にする", func(t *testing.T) {
			t.Parallel()
			check(t, nil, nil, "", apperror.ErrInternal)
		})
		t.Run("別の発行元の解決結果を拒否する", func(t *testing.T) {
			t.Parallel()
			other, err := auth.New(principal.Subject(), "https://other.example", nil, nil)
			require.NoError(t, err)
			resolved, err := other.WithUserID(uuidtestkit.NewTestFromSalt(t, "other-issuer"))
			require.NoError(t, err)
			check(t, resolved, nil, "", apperror.ErrInternal)
		})
		t.Run("別の主体の解決結果を拒否する", func(t *testing.T) {
			t.Parallel()
			other, err := auth.New("other-subject", principal.Issuer(), nil, nil)
			require.NoError(t, err)
			resolved, err := other.WithUserID(uuidtestkit.NewTestFromSalt(t, "other-subject"))
			require.NoError(t, err)
			check(t, resolved, nil, "", apperror.ErrInternal)
		})
		t.Run("成功結果とエラーの混在を拒否する", func(t *testing.T) {
			t.Parallel()
			check(t, active, auth.ErrIdentityNotFound, "", apperror.ErrInternal)
		})
		t.Run("依存障害を保持する", func(t *testing.T) {
			t.Parallel()
			check(t, nil, apperror.ErrUnavailable, "", apperror.ErrUnavailable)
		})
		t.Run("キャンセルを保持する", func(t *testing.T) {
			t.Parallel()
			check(t, nil, apperror.ErrCanceled, "", apperror.ErrCanceled)
		})
		t.Run("検証済みの本人がいない場合は照会を行わない", func(t *testing.T) {
			t.Parallel()
			resolver := authmock.NewMockIdentityResolver(gomock.NewController(t))
			uc := New(resolver, observability.NewNoopTracerFactory(t))
			got, err := uc.GetStatus(t.Context(), nil)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
			assert.Empty(t, got)
		})
	})
}
