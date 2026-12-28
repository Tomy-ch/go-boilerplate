package errorhandler

import (
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/controller/server"
	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
)

const (
	errorLevelBoundHTTPStatus = 500
)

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
	obsCfg config.ObservabilityConfig,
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
