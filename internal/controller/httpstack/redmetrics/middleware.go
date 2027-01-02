package redmetrics

import (
	"time"

	"go-boilerplate/internal/controller/httpstack/ops"
	"go-boilerplate/internal/controller/httpstack/streampath"
	"go-boilerplate/internal/controller/server"

	"github.com/labstack/echo/v5"
)

// Middleware は、HTTP リクエストの count / duration / status を計測する Echo ミドルウェアを返します。
// Observe は 1 リクエストにつき最大 1 回呼びます。運用系パスと SSE として確定した接続は除外し、確定前の拒否は計測します。
// レスポンスを取り出せない場合は計測せず素通しします。
// 計測時点と限界は README.md、SSE の除外理由は ../streampath/README.md を参照してください。
func Middleware(rec Recorder) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if ops.IsOpsPath(c.Request().URL.Path) {
				return next(c)
			}

			res := server.ResponseOf(c)
			if res == nil {
				return next(c)
			}

			start := time.Now()
			method := methodLabel(c.Request().Method)

			defer server.RecordOnCompletion(res, func() {
				if streampath.IsCommittedStream(res.Header()) {
					return
				}

				status := normalizeStatus(res.Status)
				rec.Observe(method, routeOf(c), status, statusClass(status), time.Since(start))
			})()

			return next(c)
		}
	}
}
