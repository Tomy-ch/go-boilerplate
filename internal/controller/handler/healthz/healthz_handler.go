//go:generate oapi-codegen --include-tags=healthz --package=gen --generate=types -o ./gen/type.gen.go ../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=healthz --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../openapi/openapi.gen.yaml

// Package healthz は、サーバーのヘルスチェックのハンドラーを提供します。
package healthz

import (
	"context"

	"go-boilerplate/internal/controller/handler/healthz/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
)

type server struct{}

// BindHandler は、liveness 用の healthz ハンドラを Echo に登録します。
func BindHandler(
	e *echo.Echo, tf observability.TracerFactory,
) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetHealthz は、サーバーのヘルスチェックを行います。
func (s *server) GetHealthz(
	_ context.Context, _ gen.GetHealthzRequestObject,
) (gen.GetHealthzResponseObject, error) {
	return gen.GetHealthz200JSONResponse(gen.HealthResponse{
		Status: "ok",
	}), nil
}
