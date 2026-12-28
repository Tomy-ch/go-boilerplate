package errorhandler

import (
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/server"

	"github.com/labstack/echo/v5"
)

// writeErrorResponse は、エラーレスポンスをクライアントに書き込みます。
// exposeDetails が false の場合、wire に送る body の details のみを落とします（resp 本体は変更しません）。
// details を出す / 出さないの方針は handleHTTPError を参照。
func writeErrorResponse(c *echo.Context, resp *response.HTTPErrorResponse, exposeDetails bool) error {
	// エラー応答はステータスによらず共有キャッシュに残さない（資格情報を query に持つ URL ごと保存させないため）。
	// 背景は errorhandler の README（Cache suppression）を参照。
	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")

	body := resp.ErrorResponseWithDetails
	if !exposeDetails {
		body.Details = nil
	}
	return c.JSON(resp.HTTPStatus, body)
}

// responseCommitted は、レスポンスがクライアントへ送出済みかを返します。
// レスポンスを取り出せない場合は未送出として扱い、エラーレスポンスの書き込みを試みます。
func responseCommitted(c *echo.Context) bool {
	res := server.ResponseOf(c)
	return res != nil && res.Committed
}
