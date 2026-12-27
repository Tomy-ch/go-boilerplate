package observability

import (
	"go-boilerplate/internal/controller/httpstack/errorhandler"
	"go-boilerplate/internal/controller/httpstack/timeout"
	obs "go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
)

// statusError は、計装に応答のステータスを伝えるために、元のエラーへステータスだけを足したものです。
type statusError struct {
	error

	status int
}

func (e *statusError) Unwrap() error { return e.error }

func (e *statusError) StatusCode() int { return e.status }

// ErrorType は、error.type 属性に statusError ではなく元のエラーの種類を記録させます。
func (e *statusError) ErrorType() string { return obs.ErrorType(e.error) }

func withResponseStatus(c *echo.Context, err error) error {
	if err == nil {
		return nil
	}
	resp, resolved := echo.ResolveResponseStatus(c.Response(), err)
	if resp != nil && resp.Committed {
		return err
	}
	status := errorhandler.StatusOf(timeout.ConvertError(c, err))
	if status == resolved {
		return err
	}

	return &statusError{error: err, status: status}
}

// withoutResponseStatus は、計装の直後に呼びます。statusError が外側へ出ると、errorhandler が元のエラーと違う応答を返すことがあります。
func withoutResponseStatus(err error) error {
	var se *statusError
	if xerrors.As(err, &se) {
		return se.error
	}

	return err
}
