//go:generate oapi-codegen --include-tags=v1/sign-ins --package=gen --generate=types -o ./gen/type.gen.go ../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/sign-ins --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../openapi/openapi.gen.yaml

// Package signin は、BFF の認証開始を受け付ける HTTP ハンドラを提供します。
package signin

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	boundary "go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/internal/usecase/signin"

	"github.com/labstack/echo/v5"
)

type server struct {
	service signin.Usecase
}

// BindHandler は、サインイン開始のルートを登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, service signin.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{service: service}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

func (s *server) PostSignIns(
	ctx context.Context, in gen.PostSignInsRequestObject,
) (gen.PostSignInsResponseObject, error) {
	if s.service == nil {
		return nil, apperror.ErrUnavailable
	}
	caller, err := ctxhelper.RequireBFF(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body == nil {
		return nil, apperror.ErrInvalidArgument
	}
	result, err := s.service.Start(ctx, signin.StartParams{
		Caller: caller, AttemptID: in.Body.AttemptId,
		Credentials: boundary.Credentials{LoginID: in.Body.LoginId, Password: in.Body.Password},
	})
	if err != nil {
		return nil, err
	}

	var body gen.SignInResponse
	switch {
	case result.Token != nil:
		token := result.Token
		err = body.FromSignInAuthenticated(gen.SignInAuthenticated{
			Status: gen.Authenticated, AccessToken: token.Value, ExpiresAt: token.ExpiresAt,
			Issuer: token.Issuer, Subject: token.Subject,
		})
	case result.Challenge != nil:
		challenge := result.Challenge
		err = body.FromSignInChallenge(gen.SignInChallenge{
			Status: gen.Challenge, Challenge: gen.Totp,
			Continuation: challenge.Continuation, ExpiresAt: challenge.ExpiresAt.UTC(),
		})
	default:
		return nil, apperror.ErrInternal
	}
	if err != nil {
		return nil, err
	}
	return gen.PostSignIns200JSONResponse{
		Body: body, Headers: gen.PostSignIns200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}
