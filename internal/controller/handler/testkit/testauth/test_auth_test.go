package testauth

import (
	"context"
	"testing"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type parentKey struct{}

func requireAuthn(ctx context.Context, t *testing.T) (auth.Authn, uuid.UUID) {
	t.Helper()

	authn, ok := ctxhelper.GetAuthn(ctx)
	require.True(t, ok)
	id, err := authn.UserID()
	require.NoError(t, err)
	return authn, id
}

func TestMakeAvailableAuthn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subjectとproviderが認証情報としてコンテキストに設定される", func(t *testing.T) {
			t.Parallel()

			subject := "test-user-id"
			authCtx := MakeAvailableAuthn(context.Background(), t, subject)

			authn, ok := ctxhelper.GetAuthn(authCtx)
			assert.True(t, ok)
			assert.Equal(t, subject, authn.Subject())
			assert.Equal(t, auth.IssuerMock, authn.Issuer())
		})

		t.Run("subjectがUUIDとして解釈できない場合、内部UserIDは未解決のままになる", func(t *testing.T) {
			t.Parallel()

			authCtx := MakeAvailableAuthn(context.Background(), t, "not-a-uuid")

			authn, ok := ctxhelper.GetAuthn(authCtx)
			require.True(t, ok)
			assert.False(t, authn.HasUserID())
		})

		t.Run("subjectがUUIDとして解釈できる場合、内部UserIDも解決済みになる", func(t *testing.T) {
			t.Parallel()

			expectedID := uuidtestkit.NewTestFromSalt(t, "make_available_authn")
			authCtx := MakeAvailableAuthn(context.Background(), t, expectedID.String())

			authn, ok := ctxhelper.GetAuthn(authCtx)
			require.True(t, ok)
			require.True(t, authn.HasUserID())
			gotID, err := authn.UserID()
			require.NoError(t, err)
			assert.Equal(t, expectedID, gotID)
		})
	})
}

func TestMakeResolvedAuthn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDでないsubjectと、渡した内部UserIDを、mockのissuerと空のscopes・claimsで設定する", func(t *testing.T) {
			t.Parallel()

			userID := uuidtestkit.NewTestFromSalt(t, "resolved_authn")

			authn, gotID := requireAuthn(MakeResolvedAuthn(context.Background(), t, "user-john-doe", userID), t)
			assert.Equal(t, "user-john-doe", authn.Subject())
			assert.Equal(t, userID, gotID)
			assert.Equal(t, auth.IssuerMock, authn.Issuer())
			assert.Equal(t, []string{}, authn.Scopes())
			assert.Equal(t, map[string]any{}, authn.Claims())
		})

		t.Run("subjectがUUIDでも、内部UserIDは渡した値になる", func(t *testing.T) {
			t.Parallel()

			subject := uuidtestkit.NewTestFromSalt(t, "resolved_authn_subject").String()
			userID := uuidtestkit.NewTestFromSalt(t, "resolved_authn_user")

			authn, gotID := requireAuthn(MakeResolvedAuthn(context.Background(), t, subject, userID), t)
			assert.Equal(t, subject, authn.Subject())
			assert.Equal(t, userID, gotID)
		})

		t.Run("subjectがゼロ値のUUIDでも、内部UserIDは渡した値になる", func(t *testing.T) {
			t.Parallel()

			subject := uuid.UUID{}.String()
			userID := uuidtestkit.NewTestFromSalt(t, "resolved_authn_user")

			authn, gotID := requireAuthn(MakeResolvedAuthn(context.Background(), t, subject, userID), t)
			assert.Equal(t, subject, authn.Subject())
			assert.Equal(t, userID, gotID)
		})

		t.Run("親のコンテキストの値を引き継ぐ", func(t *testing.T) {
			t.Parallel()

			parent := context.WithValue(context.Background(), parentKey{}, "parent")

			ctx := MakeResolvedAuthn(parent, t, "subject", uuidtestkit.NewTestFromSalt(t, "resolved_authn"))
			assert.Equal(t, "parent", ctx.Value(parentKey{}))
		})

		t.Run("認証済みの同じ親から作った2つの認証情報は、互いにも親にも影響しない", func(t *testing.T) {
			t.Parallel()

			parentID := uuidtestkit.NewTestFromSalt(t, "resolved_authn_parent")
			firstID := uuidtestkit.NewTestFromSalt(t, "resolved_authn_first")
			secondID := uuidtestkit.NewTestFromSalt(t, "resolved_authn_second")

			parent := MakeResolvedAuthn(context.Background(), t, "parent", parentID)
			first := MakeResolvedAuthn(parent, t, "first", firstID)
			second := MakeResolvedAuthn(parent, t, "second", secondID)

			for _, want := range []struct {
				ctx     context.Context
				subject string
				userID  uuid.UUID
			}{{parent, "parent", parentID}, {first, "first", firstID}, {second, "second", secondID}} {
				authn, gotID := requireAuthn(want.ctx, t)
				assert.Equal(t, want.subject, authn.Subject())
				assert.Equal(t, want.userID, gotID)
			}
		})
	})
}
