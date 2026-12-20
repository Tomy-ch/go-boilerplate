//go:generate oapi-codegen --include-tags=v1/sign-ins --package=gen --generate=types -o ./gen/type.gen.go ../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/sign-ins --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../openapi/openapi.gen.yaml

package signins

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/gen"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
)

type server struct {
	tracer observability.LayerTracer
}

// BindHandler は、サインインと追加認証のルートを登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{tracer: tf.Controller()}, nil))
}

func (s *server) PostSignIns(
	ctx context.Context, _ gen.PostSignInsRequestObject,
) (gen.PostSignInsResponseObject, error) {
	_, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	return nil, apperror.ErrUnavailable
}
