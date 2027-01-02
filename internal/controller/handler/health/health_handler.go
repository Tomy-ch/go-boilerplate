//go:generate oapi-codegen --include-tags=health --package=gen --generate=types -o ./gen/type.gen.go ../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=health --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../openapi/openapi.gen.yaml

// Package health は、サーバーのヘルスチェックのハンドラーを提供します。
package health

import (
	"context"

	"go-boilerplate/internal/controller/handler/health/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
)

type server struct{}

// BindHandler は、ヘルスチェック（health）ハンドラを Echo に登録します。
func BindHandler(
	e *echo.Echo, tf observability.TracerFactory,
) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetHealth は、サーバーのヘルスチェックを行います。
func (s *server) GetHealth(_ context.Context, _ gen.GetHealthRequestObject) (gen.GetHealthResponseObject, error) {
	return gen.GetHealth200JSONResponse(gen.HealthResponse{
		Status: "ok",
	}), nil
}
