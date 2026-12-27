package observability

import (
	obs "go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
)

// StrictMiddleware は、生成された Strict Handler の操作を span の中で実行するミドルウェアを返します。
// span の名前は、lt の層とパッケージの後ろに operationID を付けたものです。パッケージは、lt を作った関数のものです。
// 後段は span を持つ Context を Request から受け取ります。後段がエラーを返しても panic しても、Request は受け取ったものに戻します。
func StrictMiddleware[H ~func(c *echo.Context, request any) (any, error)](
	lt obs.LayerTracer,
) func(f H, operationID string) H {
	return func(f H, operationID string) H {
		return func(c *echo.Context, request any) (any, error) {
			received := c.Request()
			ctx, endSpan := lt.StartNamed(received.Context(), operationID)
			defer endSpan()

			c.SetRequest(received.WithContext(ctx))
			defer c.SetRequest(received)

			return f(c, request)
		}
	}
}
