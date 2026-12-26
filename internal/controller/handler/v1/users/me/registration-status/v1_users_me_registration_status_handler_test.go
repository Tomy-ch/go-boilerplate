package registrationstatus

import (
	"net/http"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/users/me/registration-status/gen"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/user/registration"
	registrationmock "go-boilerplate/internal/usecase/user/registration/mock"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestBindHandler(t *testing.T) {
	t.Parallel()

	e := echo.New()
	uc := registrationmock.NewMockUsecase(gomock.NewController(t))
	BindHandler(e, observability.NewNoopTracerFactory(t), uc)

	routes := e.Router().Routes()
	require.Len(t, routes, 1)
	assert.Equal(t, http.MethodGet, routes[0].Method)
	assert.Equal(t, "/v1/users/me/registration-status", routes[0].Path)
}

func Test_server_GetUsersMeRegistrationStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証済みの本人を照会し登録済みの結果をキャッシュ禁止で返す", func(t *testing.T) {
			t.Parallel()
			principal, err := auth.New("subject", "https://issuer.example", nil, nil)
			require.NoError(t, err)
			ctx := ctxhelper.WithAuthn(t.Context())
			require.True(t, ctxhelper.SetAuthn(ctx, *principal))
			uc := registrationmock.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().GetStatus(gomock.Any(), principal).Return(registration.Registered, nil)
			handler := &server{tracer: observability.NewMockControllerLayerTracer(t), uc: uc}
			res, err := handler.GetUsersMeRegistrationStatus(ctx, gen.GetUsersMeRegistrationStatusRequestObject{})
			require.NoError(t, err)
			got, ok := res.(gen.GetUsersMeRegistrationStatus200JSONResponse)
			require.True(t, ok)
			assert.Equal(t, gen.Registered, got.Body.Status)
			assert.Equal(t, "no-store", got.Headers.CacheControl)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("認証情報がなければ照会せず未認証を返す", func(t *testing.T) {
			t.Parallel()
			uc := registrationmock.NewMockUsecase(gomock.NewController(t))
			handler := &server{tracer: observability.NewMockControllerLayerTracer(t), uc: uc}
			res, err := handler.GetUsersMeRegistrationStatus(t.Context(), gen.GetUsersMeRegistrationStatusRequestObject{})
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
			assert.Nil(t, res)
		})
	})
}
