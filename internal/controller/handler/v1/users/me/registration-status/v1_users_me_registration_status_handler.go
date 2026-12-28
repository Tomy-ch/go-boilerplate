//go:generate oapi-codegen --include-tags=v1/users/me/registration-status --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/users/me/registration-status --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../../openapi/openapi.gen.yaml

// Package registrationstatus は、本人の登録状態を返す HTTP ハンドラを提供します。
package registrationstatus

import (
	"context"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/users/me/registration-status/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/user/registration"

	"github.com/labstack/echo/v5"
)

type server struct {
	uc registration.Usecase
}

// BindHandler は、本人の登録状態を返すルートを登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc registration.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{uc: uc}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

func (s *server) GetUsersMeRegistrationStatus(
	ctx context.Context, _ gen.GetUsersMeRegistrationStatusRequestObject,
) (gen.GetUsersMeRegistrationStatusResponseObject, error) {
	principal, err := ctxhelper.RequireAuthn(ctx)
	if err != nil {
		return nil, err
	}
	status, err := s.uc.GetStatus(ctx, &principal)
	if err != nil {
		return nil, err
	}
	return gen.GetUsersMeRegistrationStatus200JSONResponse{
		Body:    gen.UserRegistrationStatusResponse{Status: gen.UserRegistrationStatusResponseStatus(status)},
		Headers: gen.GetUsersMeRegistrationStatus200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}
