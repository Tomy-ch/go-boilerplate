// Package errorhandler は、HTTPエラーハンドリングに関する機能を提供します。
package errorhandler

import (
	"net/http"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/controller/httpstack/requestid"
	"go-boilerplate/internal/controller/server"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
)

const (
	lowerBoundHTTPStatus      = 400
	upperBoundHTTPStatus      = 600
	errorLevelBoundHTTPStatus = 500
)

// Policies は、OpenAPI spec から起動時に前計算し、リクエストごとに参照するポリシー群です。
type Policies struct {
	// detail は、レスポンスに details を含めてよいエンドポイントかを判定します(未 opt-in なら fail-closed で落とす)。
	detail DetailPolicy
	// allow は、405 レスポンスへ返す Allow ヘッダーの値を解決します。
	allow AllowPolicy
	// redact は、ログへ出す前に URI と query から資格情報を取り除きます。
	redact redaction.Redactor
}

// NewPolicies は、エラーハンドラが request ごとに参照するポリシーをまとめます。
// 3 つを一度に要求するのは、秘匿（redact）だけを埋め忘れた Policies を組み立てられないようにするためです。
func NewPolicies(detail DetailPolicy, allow AllowPolicy, redact redaction.Redactor) Policies {
	return Policies{detail: detail, allow: allow, redact: redact}
}

// New は、NewHTTPErrorHandler で生成したハンドラを Echo の HTTPErrorHandler として登録します。
func New(
	e *echo.Echo,
	policies Policies,
	log logging.Logger,
	lf logging.LogFieldBuilder,
	obsCfg *config.ObservabilityConfig,
) {
	e.HTTPErrorHandler = NewHTTPErrorHandler(policies, log, lf, obsCfg)
}

// NewHTTPErrorHandler は、echo.HTTPErrorHandler を生成して返します。
func NewHTTPErrorHandler(
	policies Policies,
	logger logging.Logger,
	lf logging.LogFieldBuilder,
	obsCfg *config.ObservabilityConfig,
) echo.HTTPErrorHandler {
	return func(c *echo.Context, err error) {
		handleHTTPError(c, policies, logger, lf, obsCfg, err)
	}
}

// StatusOf は、err の正規化で決まる HTTP ステータスを返します。err は変更しません。
func StatusOf(err error) int {
	return resolveHTTPError(err).HTTPStatus
}

// handleHTTPError は、HTTPエラーを処理し、適切なレスポンスをクライアントに返します。
func handleHTTPError(
	c *echo.Context,
	policies Policies,
	logger logging.Logger,
	lf logging.LogFieldBuilder,
	obsCfg *config.ObservabilityConfig,
	err error,
) {
	if handled, _ := ctxhelper.GetErrorHandledFromEcho(c); handled {
		return
	}
	ctxhelper.SetErrorHandledToEcho(c, true)

	resp := normalizeHTTPError(err, requestid.GetRequestIDFromResponse(c))

	// details を持つレスポンスは、エンドポイントが OpenAPI で opt-in している場合のみクライアントへ返す。
	// resp 本体(とログ)には details を残し、クライアント wire だけを落とす(fail-closed)。
	exposeDetails := resp.Details == nil || policies.detail.Allows(c.Request())

	if !responseCommitted(c) {
		setAllowHeader(c, policies.allow, resp.HTTPStatus)
		if writeErr := writeErrorResponse(c, resp, exposeDetails); writeErr != nil {
			reqIn := server.BuildHTTPRequestLogInput(c, logging.EventTypeError, policies.redact)
			writeErrFields := []*logging.Field{logging.String(logging.InternalErrorKey, writeErr.Error())}
			fields := append(lf.BuildHTTPRequestFields(reqIn), writeErrFields...)
			logger.Named("errorhandler.handleHTTPError").Error(c.Request().Context(), "failed to write error response", fields...)
			// ヘッダ送出途中の失敗ではレスポンスが commit 済みになり得るため、未 commit 時のみ 500 を書く。
			if !responseCommitted(c) {
				c.Response().WriteHeader(http.StatusInternalServerError)
			}
			return
		}
	}

	// リカバリ済みのパニックは middleware.recover が既にログ済みのため、二重ログを抑止する（500 応答は返す）。
	if recovered, _ := ctxhelper.GetRecoveredFromEcho(c); !recovered {
		logHTTPError(c, policies.redact, logger, lf, obsCfg, resp)
	}
}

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

// normalizeHTTPError は、HTTPエラーを正規化し、エラーレスポンスを生成します。
// リクエストIDを付与し、エラーの詳細を含めます。
func normalizeHTTPError(
	err error,
	requestID string,
) *response.HTTPErrorResponse {
	res := resolveHTTPError(err)
	res.RequestId = requestID
	return res
}

// resolveHTTPError は、err に対応するエラーレスポンスを返します。err が HTTPErrorResponse なら同じ値を返すことがあります。
func resolveHTTPError(err error) *response.HTTPErrorResponse {
	var he *response.HTTPErrorResponse
	if xerrors.As(err, &he) {
		// ステータスがエラー域外(400〜599 外)の不正な HTTPErrorResponse は、Internal を真とみなして 500 系へ矯正する。
		if !isErrorStatus(he.HTTPStatus) {
			res := response.NewHTTPErrorFromAppError(he.Internal)
			if he.Details != nil {
				res.Details = he.Details
			}
			return res
		}
		return he
	}

	if res := normalizeEchoHTTPError(err); res != nil {
		return res
	}

	return response.NewHTTPErrorFromAppError(err)
}

// responseCommitted は、レスポンスがクライアントへ送出済みかを返します。
// レスポンスを取り出せない場合は未送出として扱い、エラーレスポンスの書き込みを試みます。
func responseCommitted(c *echo.Context) bool {
	res := server.ResponseOf(c)
	return res != nil && res.Committed
}

// httpErrorField は、HTTPエラーに関するログフィールドを生成します。
func httpErrorField(
	c *echo.Context,
	lf logging.LogFieldBuilder,
	red redaction.Redactor,
	he *response.HTTPErrorResponse,
) []*logging.Field {
	fields := []*logging.Field{
		logging.Int(logging.StatusKey, he.HTTPStatus),
		logging.String(logging.ErrorCodeKey, he.Code),
		logging.String(logging.ErrorMessageKey, he.Message),
		logging.String(logging.RequestIDKey, he.RequestId),
	}
	fields = append(fields, lf.BuildHTTPRequestFields(server.BuildHTTPRequestLogInput(c, logging.EventTypeError, red))...)
	if he.Details != nil {
		fields = append(fields, logging.Strings(logging.ErrorDetailsKey, *he.Details))
	}
	if he.Internal != nil {
		additionalFields := []*logging.Field{
			logging.String(logging.InternalErrorKey, he.Internal.Error()),
			logging.Stacktrace(logging.InternalStackTraceKey, he.Internal),
		}
		fields = append(fields, additionalFields...)
	}
	return fields
}

// logHTTPError は、HTTPエラーをログに記録します。
func logHTTPError(
	c *echo.Context,
	red redaction.Redactor,
	logger logging.Logger,
	lf logging.LogFieldBuilder,
	obsCfg *config.ObservabilityConfig,
	he *response.HTTPErrorResponse,
) {
	if !obsCfg.IsTargetStatusCode(he.HTTPStatus) {
		return
	}
	fields := httpErrorField(c, lf, red, he)
	ctx := c.Request().Context()
	switch {
	case he.HTTPStatus >= errorLevelBoundHTTPStatus:
		logger.Error(ctx, "errorhandler.server_error", fields...)
	default:
		logger.Warn(ctx, "errorhandler.client_error", fields...)
	}
}

// isErrorStatus は、HTTPステータスコードがエラー範囲（400〜599）にあるかをチェックします。
func isErrorStatus(
	s int,
) bool {
	return lowerBoundHTTPStatus <= s && s < upperBoundHTTPStatus
}
