// Package timeout は、リクエスト全体の deadline budget を設定するミドルウェアを提供します。
package timeout

import (
	"context"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/httpstack/streampath"
	"go-boilerplate/pkg/xerrors"
)

const appliedKey = "timeout.applied"

// Middleware は、リクエスト context に timeout の deadline を設定するミドルウェアを返します。
// deadline 超過は apperror.ErrUnavailable(503) へ、それ以外のエラーはそのまま伝播します。
// SSE stream endpoint だけには deadline を設定しません — 接続は分単位で開き続けるのが正常な状態で、
// 単一 budget を当てると必ず途中で切れます。接続側の境界（write deadline・heartbeat・
// connection maximum lifetime）がこの budget の代わりを務めます。
// 単一 deadline budget の共有と ContextTimeout を基底に選んだ理由は README を参照してください。
func Middleware(timeout time.Duration) echo.MiddlewareFunc {
	return middleware.ContextTimeoutWithConfig(middleware.ContextTimeoutConfig{
		Timeout: timeout,
		Skipper: func(c *echo.Context) bool {
			if streampath.Is(c.Request().URL.Path) {
				return true
			}
			c.Set(appliedKey, true)
			return false
		},
		ErrorHandler: ConvertError,
	})
}

// ConvertError は、[Middleware] が呼び出し元へ返すエラーを返します。
// deadline 超過なら apperror.ErrUnavailable を加え、それ以外と、[Middleware] がこのリクエストに deadline を設定していないときは err をそのまま返します。
// apperror.ErrOutcomeUnknown を含むエラーには加えません。確定したかもしれない処理に、やり直してよいという応答を返さないためです。
func ConvertError(c *echo.Context, err error) error {
	if applied, _ := c.Get(appliedKey).(bool); !applied || !xerrors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if xerrors.Is(err, apperror.ErrOutcomeUnknown) {
		return err
	}
	return xerrors.Join(apperror.ErrUnavailable, err)
}
