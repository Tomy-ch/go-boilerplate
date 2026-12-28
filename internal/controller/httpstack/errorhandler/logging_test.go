package errorhandler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/handler/testkit/testspan"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_logHTTPError(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	obsCfg := config.NewObservabilityConfig(cfg)
	lf := logging.NewTestLogFieldBuilder(t)

	newEchoCtx := func(t *testing.T) (*echo.Context, func()) {
		t.Helper()
		e := echo.New()
		ctx := context.Background()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/p", nil)
		req.RemoteAddr = "9.8.7.6:1234"
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		return testspan.StartTestSpanForEcho(t, c)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("監視対象外のステータスコードはログ出力されない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			c, end := newEchoCtx(t)
			defer end()

			he := &response.HTTPErrorResponse{
				Code:       "C302",
				Message:    "M302",
				RequestId:  "r302",
				HTTPStatus: http.StatusFound,
			}

			logHTTPError(c, redaction.Redactor{}, logger, lf, obsCfg, he)

			assert.Equal(t, 0, observed.Len())
		})

		t.Run("500以上はErrorログとして出力される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			c, end := newEchoCtx(t)
			defer end()

			he := &response.HTTPErrorResponse{
				Code:       "C500",
				Message:    "M500",
				RequestId:  "r500",
				HTTPStatus: http.StatusInternalServerError,
			}

			logHTTPError(c, redaction.Redactor{}, logger, lf, obsCfg, he)

			entries := observed.FilterMessage("errorhandler.server_error").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "error", entries[0].Level.String())
			assert.Equal(t, 0, observed.FilterMessage("errorhandler.client_error").Len())
			assert.Equal(t, logging.EventTypeError, entries[0].ContextMap()[logging.EventTypeKey])
		})

		t.Run("500を超えるステータスもErrorログとして出力される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			c, end := newEchoCtx(t)
			defer end()

			he := &response.HTTPErrorResponse{
				Code:       "C503",
				Message:    "M503",
				RequestId:  "r503",
				HTTPStatus: http.StatusServiceUnavailable,
			}

			logHTTPError(c, redaction.Redactor{}, logger, lf, obsCfg, he)

			entries := observed.FilterMessage("errorhandler.server_error").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "error", entries[0].Level.String())
			assert.Equal(t, 0, observed.FilterMessage("errorhandler.client_error").Len())
		})

		t.Run("400〜499はWarnログとして出力される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			c, end := newEchoCtx(t)
			defer end()

			he := &response.HTTPErrorResponse{
				Code:       "C404",
				Message:    "M404",
				RequestId:  "r404",
				HTTPStatus: http.StatusNotFound,
			}

			logHTTPError(c, redaction.Redactor{}, logger, lf, obsCfg, he)

			entries := observed.FilterMessage("errorhandler.client_error").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "warn", entries[0].Level.String())
			assert.Equal(t, 0, observed.FilterMessage("errorhandler.server_error").Len())
			assert.Equal(t, logging.EventTypeError, entries[0].ContextMap()[logging.EventTypeKey])
		})
	})
}

func Test_httpErrorField(t *testing.T) {
	t.Parallel()

	lf := logging.NewTestLogFieldBuilder(t)

	newEchoCtx := func(t *testing.T) *echo.Context {
		t.Helper()
		e := echo.New()
		ctx := context.Background()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/p", nil)
		rec := httptest.NewRecorder()
		return e.NewContext(req, rec)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DetailsとInternalがnilの場合、基本フィールドが含まれる", func(t *testing.T) {
			t.Parallel()

			c := newEchoCtx(t)
			he := &response.HTTPErrorResponse{
				Code:       "E_TEST",
				Message:    "m",
				RequestId:  "rid",
				HTTPStatus: http.StatusBadRequest,
			}

			fields := httpErrorField(c, lf, redaction.Redactor{}, he)

			assert.GreaterOrEqual(t, len(fields), 4)
			assert.Contains(t, fields, logging.Int(logging.StatusKey, he.HTTPStatus))
			assert.Contains(t, fields, logging.String(logging.ErrorCodeKey, he.Code))
			assert.Contains(t, fields, logging.String(logging.ErrorMessageKey, he.Message))
			assert.Contains(t, fields, logging.String(logging.RequestIDKey, he.RequestId))
		})

		t.Run("DetailsとInternalがある場合、内部情報フィールドが含まれる", func(t *testing.T) {
			t.Parallel()

			c := newEchoCtx(t)
			details := []string{"d1", "d2"}
			internalErr := xerrors.New("internal err")
			he := &response.HTTPErrorResponse{
				Code:       "E_INT",
				Message:    "m2",
				Details:    &details,
				RequestId:  "rid2",
				HTTPStatus: http.StatusInternalServerError,
				Internal:   internalErr,
			}

			fields := httpErrorField(c, lf, redaction.Redactor{}, he)

			assert.Contains(t, fields, logging.Strings(logging.ErrorDetailsKey, details))
			assert.Contains(t, fields, logging.String(logging.InternalErrorKey, he.Internal.Error()))
			assert.Contains(t, fields, logging.Stacktrace(logging.InternalStackTraceKey, he.Internal))
		})

		t.Run("秘匿対象のqueryはリクエストフィールドから値が置き換わる", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw-secret", nil)
			c := e.NewContext(req, httptest.NewRecorder())
			he := &response.HTTPErrorResponse{
				Code: "UNAUTHORIZED", Message: "m", RequestId: "rid",
				HTTPStatus: http.StatusUnauthorized,
			}

			fields := httpErrorField(c, lf, redaction.New([]string{"ticket"}), he)

			assert.Contains(t, fields, logging.String(logging.URIKey, "/v1/streams/s?ticket="+redaction.RedactedValue))
			text := loggedJSON(c.Request().Context(), t, fields)
			assert.NotContains(t, text, "raw-secret")
			assert.Contains(t, text, redaction.RedactedValue)
		})

		t.Run("Detailsのみがある場合、detailsフィールドが追加されInternal系フィールドは追加されない", func(t *testing.T) {
			t.Parallel()

			c := newEchoCtx(t)
			details := []string{"d1", "d2"}
			he := &response.HTTPErrorResponse{
				Code:       "E_DETAILS",
				Message:    "m3",
				RequestId:  "rid3",
				HTTPStatus: http.StatusBadRequest,
			}

			baseline := httpErrorField(c, lf, redaction.Redactor{}, he)
			he.Details = &details

			fields := httpErrorField(c, lf, redaction.Redactor{}, he)

			assert.Contains(t, fields, logging.Strings(logging.ErrorDetailsKey, details))
			assert.Len(t, fields, len(baseline)+1)
		})

		t.Run("Internalのみがある場合、内部エラーとスタックトレースのフィールドが追加されDetailsフィールドは追加されない", func(t *testing.T) {
			t.Parallel()

			c := newEchoCtx(t)
			internalErr := xerrors.New("internal err")
			he := &response.HTTPErrorResponse{
				Code:       "E_INTERNAL",
				Message:    "m4",
				RequestId:  "rid4",
				HTTPStatus: http.StatusInternalServerError,
			}

			baseline := httpErrorField(c, lf, redaction.Redactor{}, he)
			he.Internal = internalErr

			fields := httpErrorField(c, lf, redaction.Redactor{}, he)

			assert.Contains(t, fields, logging.String(logging.InternalErrorKey, internalErr.Error()))
			assert.Contains(t, fields, logging.Stacktrace(logging.InternalStackTraceKey, internalErr))
			assert.Len(t, fields, len(baseline)+2)
		})
	})
}

// loggedJSON は、fields をそのままログに書いたときに出力へ載る全フィールドを JSON にしたものです。
// どのキーに載ったかを問わず生値の有無を見るために使います。
func loggedJSON(ctx context.Context, t *testing.T, fields []*logging.Field) string {
	t.Helper()
	logger, observed := logging.NewObservedTestLogger(t)
	logger.Info(ctx, "probe", fields...)
	entries := observed.All()
	require.Len(t, entries, 1)
	raw, err := json.Marshal(entries[0].ContextMap())
	require.NoError(t, err)
	return string(raw)
}
