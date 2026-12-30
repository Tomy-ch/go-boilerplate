// Package oapi は、OpenAPIに関連するHTTPスタックの機能を提供します。
package oapi

import (
	"net/http"
	"strconv"
	"time"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/server"
	"go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/pkg/xerrors"

	echomw "github.com/labstack/echo/v5/middleware"
	oapimw "github.com/oapi-codegen/echo-v5-middleware"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v5"
)

// Middleware は、OpenAPI スキーマでリクエストを検証し、authFunc で認証します。
// authFunc は、サインインの BFF 認証結果を含め、リクエストコンテキストに認証結果を書き込めます。
// 認証が失敗したリクエストは、spec がそれを任意と宣言していてもハンドラへ到達しません。
// 検証の途中で本文が上限を超えたと分かったリクエストは、413 で拒否します。
// サインインと追加認証の Echo HTTP エラーは、ステータスを保ち、メッセージを空にして返します。
func Middleware(
	spec *openapi3.T,
	skipper echomw.Skipper,
	authFunc openapi3filter.AuthenticationFunc,
) echo.MiddlewareFunc {
	oapiValidator := oapimw.OapiRequestValidatorWithOptions(spec, &oapimw.Options{
		SilenceServersWarning: true,
		Skipper:               skipper,
		ErrorHandler:          restoreBodyLimitStatus,
		Options: openapi3filter.Options{
			AuthenticationFunc: authFunc,
		},
	})

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			req := c.Request()
			isSignIn := server.IsSignInPath(req.URL.Path)
			if isSignIn {
				c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
				req = req.WithContext(ctxhelper.WithBFF(req.Context()))
			}
			req = req.WithContext(ctxhelper.WithStreamGrant(ctxhelper.WithAuthn(req.Context())))
			c.SetRequest(req)

			err := oapiValidator(failClosed(next))(c)
			if isSignIn {
				setSignInRetryAfter(c, err)
			}
			var httpErr *echo.HTTPError
			if isSignIn && xerrors.As(err, &httpErr) {
				return echo.NewHTTPError(httpErr.Code, "")
			}
			return err
		}
	}
}

// restoreBodyLimitStatus は、本文が上限を超えたために検証が 400 で失敗したとき、原因を保ったまま 413 にして返します。
// 認証の失敗を含むそれ以外の失敗は、そのまま返します。
func restoreBodyLimitStatus(_ *echo.Context, err *echo.HTTPError) error {
	if err.Code == http.StatusBadRequest && xerrors.Is(err, echo.ErrStatusRequestEntityTooLarge) {
		return echo.NewHTTPError(http.StatusRequestEntityTooLarge, "").Wrap(err)
	}
	return err
}

func setSignInRetryAfter(c *echo.Context, err error) {
	var limited *signin.RateLimitError
	if !xerrors.As(err, &limited) {
		return
	}
	seconds := int64(limited.Delay / time.Second)
	if limited.Delay%time.Second != 0 {
		seconds++
	}
	c.Response().Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
}

// failClosed は、認証に失敗したリクエストをハンドラへ到達させず、その失敗を返します。
// 認証を任意と宣言した operation でも、提示されたうえで検証に失敗した資格情報は通さない。
// 根拠は ADR-0021 (optional-authentication-fail-closed) と README.md「Fail-closed authentication」。
func failClosed(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if err := ctxhelper.AuthnFailure(c.Request().Context()); err != nil {
			return err
		}
		return next(c)
	}
}
