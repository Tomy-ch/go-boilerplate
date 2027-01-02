package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/usecase/boundary/signin"
	signinmock "go-boilerplate/internal/usecase/boundary/signin/mock"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func bffInput(req *http.Request, operation string) *openapi3filter.AuthenticationInput {
	return &openapi3filter.AuthenticationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: req,
			Route:   &routers.Route{Operation: &openapi3.Operation{OperationID: operation}},
		},
	}
}

func TestBFF_Authenticate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TLSの認証対象操作で検証したBFFを渡す", func(t *testing.T) {
			t.Parallel()
			ctx := ctxhelper.WithBFF(t.Context())
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://localhost/v1/sign-ins/challenges", nil)
			req.Header.Set(bffHeader, "fixture")
			expected := signin.Caller{Issuer: "fixture-issuer", Subject: "fixture-bff"}
			verifier := signinmock.NewMockCallerVerifier(gomock.NewController(t))
			verifier.EXPECT().Verify(req.Context(), "fixture").Return(expected, nil)
			require.NoError(t, NewBFF(verifier).Authenticate(t.Context(), bffInput(req, "PostSignInChallenges")))
			caller, err := ctxhelper.RequireBFF(ctx)
			require.NoError(t, err)
			assert.Equal(t, expected, caller)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("平文と重複ヘッダーと対象外操作では検証器を呼ばない", func(t *testing.T) {
			t.Parallel()
			ctx := ctxhelper.WithBFF(t.Context())
			verifier := NewBFF(nil)
			plain := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/sign-ins", nil)
			plain.Header.Set(bffHeader, "fixture")
			require.ErrorIs(t, verifier.Authenticate(t.Context(), bffInput(plain, "PostSignIns")), apperror.ErrUnauthenticated)

			tls := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://localhost/v1/sign-ins", nil)
			tls.Header.Set(bffHeader, "fixture")
			require.ErrorIs(t, verifier.Authenticate(t.Context(), bffInput(tls, "PostUsers")), apperror.ErrUnauthenticated)
			tls.Header.Add(bffHeader, "second fixture")
			require.ErrorIs(t, verifier.Authenticate(t.Context(), bffInput(tls, "PostSignIns")), apperror.ErrUnauthenticated)
			_, err := ctxhelper.RequireBFF(ctx)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})
	})
}

func TestNewBFF(t *testing.T) {
	t.Parallel()
	require.NotNil(t, NewBFF(nil))
}

func TestBFF_Scheme(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "BffServiceAuth", NewBFF(nil).Scheme())
}
