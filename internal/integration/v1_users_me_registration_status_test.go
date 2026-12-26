package integration

import (
	"encoding/json"
	"net/http"
	"testing"

	"go-boilerplate/internal/apperror"
	registrationstatus "go-boilerplate/internal/controller/handler/v1/users/me/registration-status"
	"go-boilerplate/internal/controller/handler/v1/users/me/registration-status/gen"
	"go-boilerplate/internal/controller/httpstack/oapi"
	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	"go-boilerplate/internal/usecase/user/registration"
	registrationmock "go-boilerplate/internal/usecase/user/registration/mock"

	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const registrationStatusPath = "/v1/users/me/registration-status"

func registrationStatusServer(
	t *testing.T, authenticator authbd.Authenticator, uc registration.Usecase,
) *Server {
	t.Helper()

	e := echo.New()
	UseAppErrorHandler(t, e)
	spec, err := validator.GetValidator()
	require.NoError(t, err)
	resolver := authmock.NewMockIdentityResolver(gomock.NewController(t))
	authenticate, err := oapiauth.NewAuthenticator(authenticator, resolver, nil)
	require.NoError(t, err)
	e.Use(oapi.Middleware(spec, nil, authenticate))

	tf := observability.NewNoopTracerFactory(t)
	registrationstatus.BindHandler(e, tf, uc)
	return StartServer(t, e)
}

func TestV1UsersMeRegistrationStatus(t *testing.T) {
	t.Parallel()

	key := newJWTKey(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の識別子が付いても検証済みの本人だけを一度照会する", func(t *testing.T) {
			t.Parallel()

			uc := registrationmock.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().GetStatus(gomock.Any(), gomock.Cond(func(principal *authbd.Authn) bool {
				return principal.Issuer() == jwtTestIssuer && principal.Subject() == jwtTestSubject && !principal.HasUserID()
			})).Return(registration.Eligible, nil)
			server := registrationStatusServer(t, newJWTAuthenticator(t, key), uc)
			token := signAccessToken(t, key, jwtlib.SigningMethodRS256, jwtAccessTokenType, validAccessClaims())

			res := server.DoJSON(http.MethodGet, registrationStatusPath+"?subject=another-subject", nil, bearerHeader(token))
			require.Equal(t, http.StatusOK, res.StatusCode)
			var body gen.UserRegistrationStatusResponse
			require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
			assert.Equal(t, gen.Eligible, body.Status)
			assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ID Token は 401 となり状態照会を実行しない", func(t *testing.T) {
			t.Parallel()

			uc := registrationmock.NewMockUsecase(gomock.NewController(t))
			server := registrationStatusServer(t, newJWTAuthenticator(t, key), uc)
			token := signAccessToken(t, key, jwtlib.SigningMethodRS256, "JWT", validAccessClaims())

			AssertErrorResponse(t, server.DoJSON(http.MethodGet, registrationStatusPath, nil, bearerHeader(token)), http.StatusUnauthorized)
		})

		t.Run("本人の照会で依存障害が起きた場合は 503 を返す", func(t *testing.T) {
			t.Parallel()

			uc := registrationmock.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().GetStatus(gomock.Any(), gomock.Any()).Return(registration.Status(""), apperror.ErrUnavailable)
			server := registrationStatusServer(t, newJWTAuthenticator(t, key), uc)
			token := signAccessToken(t, key, jwtlib.SigningMethodRS256, jwtAccessTokenType, validAccessClaims())

			AssertErrorResponse(t, server.DoJSON(http.MethodGet, registrationStatusPath, nil, bearerHeader(token)), http.StatusServiceUnavailable)
		})
	})
}
