package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"go-boilerplate/internal/apperror"
	signin "go-boilerplate/internal/controller/handler/v1/sign-ins"
	signinchallenges "go-boilerplate/internal/controller/handler/v1/sign-ins/challenges"
	"go-boilerplate/internal/controller/httpstack/oapi"
	"go-boilerplate/internal/controller/httpstack/oapi/auth"
	schememock "go-boilerplate/internal/controller/httpstack/oapi/auth/mock"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/di/server/extension/instrumentation"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	signInsPath     = "/v1/sign-ins"
	challengesPath  = "/v1/sign-ins/challenges"
	serviceHeader   = "X-Bff-Credential"
	serviceFixture  = "synthetic-bff-credential"
	startFixture    = `{"attemptId":"attempt-example-0001","loginId":"example","password":"synthetic-password"}`
	continueFixture = `{"attemptId":"attempt-example-0001","continuation":"handle-example-0001","challenge":"totp","code":"012345"}`
)

func mockBFF(t *testing.T, calls int) auth.SchemeAuthenticator {
	t.Helper()
	scheme := schememock.NewMockSchemeAuthenticator(gomock.NewController(t))
	scheme.EXPECT().Scheme().Return("BffServiceAuth").AnyTimes()
	scheme.EXPECT().Authenticate(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, input *openapi3filter.AuthenticationInput) error {
			if input.RequestValidationInput.Request.Header.Get(serviceHeader) != serviceFixture {
				return apperror.ErrUnauthenticated
			}
			return nil
		},
	).Times(calls)
	return scheme
}

func signInsServer(t *testing.T, logger logging.Logger, schemes ...auth.SchemeAuthenticator) *Server {
	t.Helper()

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	ctrl := gomock.NewController(t)
	authenticate, err := auth.NewAuthenticator(
		authmock.NewMockAuthenticator(ctrl), authmock.NewMockIdentityResolver(ctrl), schemes,
	)
	require.NoError(t, err)

	e := echo.New()
	UseAppErrorHandlerWithLogger(t, e, logger,
		instrumentation.LoggingMiddleware(logger, logging.NewTestLogFieldBuilder(t), redaction.FromSpec(spec)).Middleware)
	e.Use(oapi.Middleware(spec, nil, authenticate))
	signin.BindHandler(e, observability.NewNoopTracerFactory(t))
	signinchallenges.BindHandler(e, observability.NewNoopTracerFactory(t))
	return StartServer(t, e)
}

func TestSignInsHTTPBoundary(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認証器が未配線なら通常のユーザーJWTや任意のヘッダーを拒否する", func(t *testing.T) {
			t.Parallel()

			server := signInsServer(t, logging.NewTestLogger(t))
			headers := bearerHeader("synthetic-user-token")
			headers.Set(serviceHeader, serviceFixture)
			start := server.Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, headers)
			assert.Equal(t, "no-store", start.Header.Get("Cache-Control"))
			AssertErrorResponse(t, start, http.StatusUnauthorized)

			challenge := server.Do(http.MethodPost, challengesPath, strings.NewReader(continueFixture), echo.MIMEApplicationJSON, nil)
			assert.Equal(t, "no-store", challenge.Header.Get("Cache-Control"))
			AssertErrorResponse(t, challenge, http.StatusUnauthorized)
		})

		t.Run("BFF を検証しても IdP が未構成なら成功を返さない", func(t *testing.T) {
			t.Parallel()

			server := signInsServer(t, logging.NewTestLogger(t), mockBFF(t, 2))
			headers := http.Header{}
			headers.Set(serviceHeader, serviceFixture)

			start := server.Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, headers)
			AssertErrorResponse(t, start, http.StatusServiceUnavailable)
			challenge := server.Do(http.MethodPost, challengesPath, strings.NewReader(continueFixture), echo.MIMEApplicationJSON, headers)
			AssertErrorResponse(t, challenge, http.StatusServiceUnavailable)
		})

		t.Run("BFF 認証器が資格情報を拒否すれば両操作が 401 を返す", func(t *testing.T) {
			t.Parallel()
			server := signInsServer(t, logging.NewTestLogger(t), mockBFF(t, 2))
			headers := http.Header{}
			headers.Set(serviceHeader, "rejected-fixture")
			start := server.Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, headers)
			AssertErrorResponse(t, start, http.StatusUnauthorized)
			challenge := server.Do(http.MethodPost, challengesPath, strings.NewReader(continueFixture), echo.MIMEApplicationJSON, headers)
			AssertErrorResponse(t, challenge, http.StatusUnauthorized)
		})

		t.Run("入力エラーで本文の値とクエリと認証ヘッダーを記録しない", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLogger(t)
			server := signInsServer(t, logger, mockBFF(t, 1))
			headers := http.Header{}
			headers.Set(serviceHeader, serviceFixture)
			invalid := `{"attemptId":"attempt-example-0001","loginId":"example","password":{"value":"synthetic-body-secret"}}`
			res := server.Do(http.MethodPost, signInsPath+"?password=synthetic-query-secret",
				strings.NewReader(invalid), echo.MIMEApplicationJSON, headers)
			assert.Equal(t, http.StatusBadRequest, res.StatusCode)
			raw, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			require.NotEmpty(t, logs.All())
			recorded := string(raw) + fmt.Sprint(logs.All())
			assert.NotContains(t, recorded, "synthetic-body-secret")
			assert.NotContains(t, recorded, "synthetic-query-secret")
			assert.NotContains(t, recorded, serviceFixture)
		})
	})
}
