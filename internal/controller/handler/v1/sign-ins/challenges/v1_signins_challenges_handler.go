//go:generate oapi-codegen --include-tags=v1/sign-ins/challenges --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/sign-ins/challenges --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package challenges は、BFF の追加認証を受け付ける HTTP ハンドラを提供します。
package challenges

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/challenges/gen"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
)

type server struct {
	tracer observability.LayerTracer
}

// BindHandler は、サインインの追加認証ルートを登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{tracer: tf.Controller()}, nil))
}

func (s *server) PostSignInChallenges(
	ctx context.Context, _ gen.PostSignInChallengesRequestObject,
) (gen.PostSignInChallengesResponseObject, error) {
	_, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	return nil, apperror.ErrUnavailable
}
