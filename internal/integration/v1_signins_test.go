package integration

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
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
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencymock "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	signinboundary "go-boilerplate/internal/usecase/boundary/signin"
	providermock "go-boilerplate/internal/usecase/boundary/signin/mock"
	txmock "go-boilerplate/internal/usecase/boundary/tx/mock"
	signinusecase "go-boilerplate/internal/usecase/signin"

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
			//nolint:contextcheck // 認証器の実装と同じく、元リクエストのスロットへ書き込む
			ctxhelper.SetBFF(input.RequestValidationInput.Request.Context(), signinboundary.Caller{Issuer: "example", Subject: "njbp"})
			return nil
		},
	).Times(calls)
	return scheme
}

func signInsServer(t *testing.T, logger logging.Logger, schemes ...auth.SchemeAuthenticator) *Server {
	t.Helper()
	return signInsServerWithService(t, logger, nil, schemes...)
}

func signInsServerWithService(t *testing.T, logger logging.Logger, service signinusecase.Usecase, schemes ...auth.SchemeAuthenticator) *Server {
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
	signin.BindHandler(e, observability.NewNoopTracerFactory(t), service)
	signinchallenges.BindHandler(e, observability.NewNoopTracerFactory(t), service)
	return StartServer(t, e)
}

func TestSignInContinuationHTTP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追加入力までトークンを返さず使用済み継続値を410で拒否する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := idempotencymock.NewMockStore(ctrl)
			store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
			manager := txmock.NewMockManager(ctrl)
			manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
			)
			now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
			token := signinboundary.Token{
				Value: "synthetic-api-token", Issuer: "example",
				Subject: "subject", ExpiresAt: now.Add(time.Hour),
			}
			ticket := signinboundary.Ticket{Kind: signinboundary.TOTP, State: "synthetic-provider-state"}
			provider := providermock.NewMockProvider(ctrl)
			provider.EXPECT().Start(gomock.Any(), signinboundary.Credentials{
				LoginID: "example", Password: "synthetic-password",
			}).Return(signinboundary.Step{Ticket: &ticket}, nil)
			provider.EXPECT().Continue(gomock.Any(), ticket, "012345").Return(signinboundary.Step{Token: &token}, nil)
			service := signinusecase.New(provider, testkit.NewMockClock(t, now), manager, store, rand.Text)
			server := signInsServerWithService(t, logging.NewTestLogger(t), service, mockBFF(t, 3))
			headers := http.Header{serviceHeader: {serviceFixture}}

			start := server.Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, headers)
			require.Equal(t, http.StatusOK, start.StatusCode)
			assert.Equal(t, "no-store", start.Header.Get("Cache-Control"))
			var challenge map[string]string
			require.NoError(t, json.NewDecoder(start.Body).Decode(&challenge))
			assert.Equal(t, "challenge", challenge["status"])
			assert.NotContains(t, challenge, "accessToken")
			assert.NotContains(t, fmt.Sprint(challenge), "synthetic-provider-state")
			require.NotEmpty(t, challenge["continuation"])

			body := strings.Replace(continueFixture, "handle-example-0001", challenge["continuation"], 1)
			completed := server.Do(http.MethodPost, challengesPath, strings.NewReader(body), echo.MIMEApplicationJSON, headers)
			require.Equal(t, http.StatusOK, completed.StatusCode)
			assert.Equal(t, "no-store", completed.Header.Get("Cache-Control"))
			var authResult map[string]string
			require.NoError(t, json.NewDecoder(completed.Body).Decode(&authResult))
			assert.Equal(t, "authenticated", authResult["status"])
			assert.Equal(t, token.Value, authResult["accessToken"])

			replay := server.Do(http.MethodPost, challengesPath, strings.NewReader(body), echo.MIMEApplicationJSON, headers)
			AssertErrorResponse(t, replay, http.StatusGone)
			assert.Equal(t, "no-store", replay.Header.Get("Cache-Control"))
		})
	})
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
