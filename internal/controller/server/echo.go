package server

import (
	"net/http"
	"time"

	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
)

// BuildHTTPRequestLogInput は、Echo コンテキストから HTTP リクエストのログ入力を組み立てます。
// eventType には呼び出し経路に応じたイベント種別（logging.EventTypeError / EventTypePanic 等）を渡す。
func BuildHTTPRequestLogInput(c *echo.Context, eventType string, red redaction.Redactor) logging.HTTPRequestLogInput {
	req := c.Request()
	return logging.HTTPRequestLogInput{
		EventType:     eventType,
		EventAt:       time.Now(),
		Method:        req.Method,
		Path:          c.Path(),
		URI:           RequestURIForLog(req, red),
		RemoteIP:      c.RealIP(),
		Host:          req.Host,
		Scheme:        c.Scheme(),
		Proto:         req.Proto,
		UserAgent:     req.UserAgent(),
		ContentType:   req.Header.Get(echo.HeaderContentType),
		ContentLength: req.ContentLength,
		QueryParams:   QueryParamsForLog(c, red),
		PathParams:    ExtractPathParams(c),
	}
}

// IsSignInPath は、URL パスがサインインまたは追加認証のパスと完全に一致するかを返します。
func IsSignInPath(path string) bool {
	return path == "/v1/sign-ins" || path == "/v1/sign-ins/challenges"
}

// RequestURIForLog は、サインインと追加認証ではエスケープ済みパスだけを返します。
// 他の操作では機密情報をマスクしたリクエスト URI を返します。
func RequestURIForLog(req *http.Request, red redaction.Redactor) string {
	if IsSignInPath(req.URL.Path) {
		return req.URL.EscapedPath()
	}
	return red.URI(req.RequestURI)
}

// QueryParamsForLog は、サインインと追加認証では nil を返します。
// 他の操作では機密情報をマスクしたクエリパラメータを返します。
func QueryParamsForLog(c *echo.Context, red redaction.Redactor) map[string][]string {
	if IsSignInPath(c.Request().URL.Path) {
		return nil
	}
	return red.QueryParams(extractQueryParams(c))
}

// ExtractPathParams は、Echoコンテキストからパスパラメータを抽出します。
func ExtractPathParams(c *echo.Context) map[string]string {
	values := c.PathValues()
	m := make(map[string]string, len(values))
	for _, v := range values {
		m[v.Name] = v.Value
	}
	return m
}

// extractQueryParams は、Echoコンテキストからクエリパラメータを抽出します。
func extractQueryParams(c *echo.Context) map[string][]string {
	// URL.Query() は呼び出し毎に新規 map を返すため、防御的コピーは不要。
	return c.Request().URL.Query()
}

// ResponseOf は、Echo コンテキストから [echo.Response] を取り出します。
// Echo v5 の Context.Response() は http.ResponseWriter を返すため、
// ステータスや Before/After フックを扱うにはこの unwrap が要ります。
// レスポンスライタが Echo のレスポンスへ辿れない場合は nil を返します。
func ResponseOf(c *echo.Context) *echo.Response {
	res, err := echo.UnwrapResponse(c.Response())
	if err != nil {
		return nil
	}
	return res
}

// RecordOnCompletion は、record を最大 1 回呼び出すように登録し、後段を呼ぶ前に defer する関数を返します。
// defer の実行時に応答が送信済みならその場で、未送信なら後の最初の本文書き込み時に record を呼びます。
func RecordOnCompletion(res *echo.Response, record func()) func() {
	var returned, recorded bool
	recordOnce := func() {
		if recorded {
			return
		}
		recorded = true
		record()
	}

	res.After(func() {
		if returned {
			recordOnce()
		}
	})

	return func() {
		returned = true
		if res.Committed {
			recordOnce()
		}
	}
}
