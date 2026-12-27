//go:generate oapi-codegen --include-tags=v1/sign-ins/challenges --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/sign-ins/challenges --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package challenges は、BFF の追加認証を受け付ける HTTP ハンドラを提供します。
package challenges

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/challenges/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/signin"

	"github.com/labstack/echo/v5"
)

type server struct {
	service signin.Usecase
}

// BindHandler は、サインインの追加認証ルートを登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, service signin.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{service: service}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

func (s *server) PostSignInChallenges(
	ctx context.Context, in gen.PostSignInChallengesRequestObject,
) (gen.PostSignInChallengesResponseObject, error) {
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
	result, err := s.service.Continue(ctx, signin.ContinueParams{
		Caller: caller, AttemptID: in.Body.AttemptId, Continuation: in.Body.Continuation,
		Kind: string(in.Body.Challenge), Code: in.Body.Code,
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
			Status: gen.Challenge, Challenge: gen.SignInChallengeChallengeTotp,
			Continuation: challenge.Continuation, ExpiresAt: challenge.ExpiresAt.UTC(),
		})
	default:
		return nil, apperror.ErrInternal
	}
	if err != nil {
		return nil, err
	}
	return gen.PostSignInChallenges200JSONResponse{
		Body: body, Headers: gen.PostSignInChallenges200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}
