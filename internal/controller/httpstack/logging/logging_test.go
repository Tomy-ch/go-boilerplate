package logging

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/controller/server"
	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type handledLog struct {
	level  string
	fields map[string]any
}

// 書き込み前の panic から復帰した後の応答を検証できるよう、Middleware は Recover の内側に置きます。
func serveHandled(t *testing.T, handler echo.HandlerFunc) []handledLog {
	t.Helper()

	logger, observed := logging.NewObservedTestLogger(t)
	e := echo.New()
	e.Use(middleware.Recover(), Middleware(logger, logging.NewTestLogFieldBuilder(t), redaction.Redactor{}))
	e.GET("/mw", handler)
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/mw", nil))

	entries := observed.FilterMessage("request handled").All()
	handled := make([]handledLog, 0, len(entries))
	for _, entry := range entries {
		handled = append(handled, handledLog{level: entry.Level.String(), fields: entry.ContextMap()})
	}

	return handled
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非nilのミドルウェアを返す", func(t *testing.T) {
			t.Parallel()

			logger := logging.NewTestLogger(t)
			lf := logging.NewTestLogFieldBuilder(t)

			assert.NotNil(t, Middleware(logger, lf, redaction.Redactor{}))
		})

		t.Run("非運用系APIでは2xxをInfoレベルで出力する", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(c *echo.Context) error {
				return c.String(http.StatusOK, "ok")
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/mw", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.NoError(t, handler(c))

			handled := observed.FilterMessage("request handled")
			require.Equal(t, 1, handled.Len())
			assert.Equal(t, "info", handled.All()[0].Level.String())
		})

		t.Run("運用系APIではログを出さず後段のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(_ *echo.Context) error {
				return echo.ErrServiceUnavailable
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/health", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.ErrorIs(t, handler(c), echo.ErrServiceUnavailable)

			assert.Zero(t, observed.Len())
		})

		t.Run("stream pathの確定前の拒否はログに出る", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(c *echo.Context) error {
				return c.JSON(http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED"})
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/streams/destination-1?ticket=x", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.NoError(t, handler(c))

			assert.Equal(t, 1, observed.FilterMessage("request handled").Len(),
				"ticket 総当たりや容量枯渇はここにしか現れないので落とさないこと")
		})

		t.Run("本文の無い204応答も応答ログを1件出す", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(c *echo.Context) error {
				return c.NoContent(http.StatusNoContent)
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/users", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.NoError(t, handler(c))

			handled := observed.FilterMessage("request handled")
			require.Equal(t, 1, handled.Len())
			assert.EqualValues(t, http.StatusNoContent, handled.All()[0].ContextMap()[logging.StatusKey])
			assert.Equal(t, 1, observed.FilterMessage("request received").Len())
		})

		t.Run("複数回に分けて書いた応答は後段の終了までの時間で1件だけ出す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				handled := serveHandled(t, func(c *echo.Context) error {
					for range 3 {
						if _, err := c.Response().Write([]byte("chunk")); err != nil {
							return err
						}
						time.Sleep(time.Second)
					}
					return nil
				})

				require.Len(t, handled, 1)
				assert.EqualValues(t, http.StatusOK, handled[0].fields[logging.StatusKey])
				assert.EqualValues(t, 3000, handled[0].fields[logging.LatencyKey])
			})
		})

		t.Run("SSEとして確定した接続は応答ログを出さない", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(c *echo.Context) error {
				c.Response().Header().Set("Content-Type", "text/event-stream")
				c.Response().WriteHeader(http.StatusOK)
				return nil
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/streams/destination-1?ticket=x", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.NoError(t, handler(c))

			assert.Zero(t, observed.FilterMessage("request handled").Len(),
				"接続が閉じるまで出ず duration も接続の長さになる 1 行を落とすこと")
			assert.Equal(t, 1, observed.FilterMessage("request received").Len(),
				"接続の試み自体は記録に残すこと")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("5xxレスポンスではErrorレベルで出力される", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)

			next := func(c *echo.Context) error {
				return c.String(http.StatusInternalServerError, "err")
			}

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/mw", nil)
			req.RemoteAddr = "203.0.113.5:45678"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := Middleware(logger, lf, redaction.Redactor{})(next)
			require.NoError(t, handler(c))

			handled := observed.FilterMessage("request handled")
			require.Equal(t, 1, handled.Len())
			assert.Equal(t, "error", handled.All()[0].Level.String())
		})

		t.Run("書いた後のエラーは後段の終了時に送ったステータスで1件だけ出す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				handled := serveHandled(t, func(c *echo.Context) error {
					if err := c.String(http.StatusOK, "partial"); err != nil {
						return err
					}
					time.Sleep(time.Second)
					return echo.ErrInternalServerError
				})

				require.Len(t, handled, 1)
				assert.EqualValues(t, http.StatusOK, handled[0].fields[logging.StatusKey])
				assert.EqualValues(t, 1000, handled[0].fields[logging.LatencyKey])
			})
		})

		t.Run("書く前のエラーはエラー応答のステータスで1件だけ出す", func(t *testing.T) {
			t.Parallel()

			handled := serveHandled(t, func(*echo.Context) error { return echo.ErrNotFound })

			require.Len(t, handled, 1)
			assert.EqualValues(t, http.StatusNotFound, handled[0].fields[logging.StatusKey])
		})

		t.Run("書く前のpanicは復帰後の500で1件だけ出す", func(t *testing.T) {
			t.Parallel()

			handled := serveHandled(t, func(*echo.Context) error { panic("boom") })

			require.Len(t, handled, 1)
			assert.EqualValues(t, http.StatusInternalServerError, handled[0].fields[logging.StatusKey])
			assert.Equal(t, "error", handled[0].level)
		})

		t.Run("レスポンスを取り出せない場合はログを出さず素通しする", func(t *testing.T) {
			t.Parallel()
			lf := logging.NewTestLogFieldBuilder(t)
			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/mw", nil)
			c := e.NewContext(req, httptest.NewRecorder())
			// Echo のレスポンスへ辿れないライタへ差し替える。
			c.SetResponse(httptest.NewRecorder())

			called := false
			handler := Middleware(logger, lf, redaction.Redactor{})(func(_ *echo.Context) error {
				called = true
				return echo.ErrServiceUnavailable
			})
			require.ErrorIs(t, handler(c), echo.ErrServiceUnavailable)

			assert.True(t, called, "ログを出せなくても後続ハンドラは実行される")
			assert.Equal(t, 0, observed.Len())
		})
	})
}

func Test_requestLog_buildRequestLogFields(t *testing.T) {
	t.Parallel()

	lf := logging.NewTestLogFieldBuilder(t)

	e := echo.New()
	ctx := context.Background()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/path?foo=bar", nil)
	req.RemoteAddr = "1.2.3.4:5678"
	req.Header.Set("User-Agent", "ua-test")
	req.Host = "example.local"
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基本フィールドを返す（trace_id/span_idはLoggerがctxから注入する）", func(t *testing.T) {
			t.Parallel()

			l := requestLog{c: c, lf: lf}
			fields := l.buildRequestLogFields(time.Now())

			assert.Contains(t, fields, logging.String(logging.MethodKey, http.MethodGet))
			assert.Contains(t, fields, logging.String(logging.URIKey, "/path?foo=bar"))
			assert.Contains(t, fields, logging.String(logging.RemoteIPKey, "1.2.3.4:5678"))
			assert.Contains(t, fields, logging.String(logging.HostKey, "example.local"))
			assert.Contains(t, fields, logging.String(logging.UserAgentKey, "ua-test"))
		})

		t.Run("秘匿対象のqueryはURIとquery_paramsの両方で値が置き換わる", func(t *testing.T) {
			t.Parallel()

			secretReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/streams/s?ticket=raw-secret&after=1", nil)
			sc := e.NewContext(secretReq, httptest.NewRecorder())

			l := requestLog{c: sc, lf: lf, red: redaction.New([]string{"ticket"})}
			fields := l.buildRequestLogFields(time.Now())

			assert.Contains(t, fields, logging.String(logging.URIKey, "/v1/streams/s?ticket="+redaction.RedactedValue+"&after=1"))
			assert.Contains(t, fields, logging.Any(logging.QueryParamsKey, map[string][]string{"ticket": {redaction.RedactedValue}, "after": {"1"}}))
			text := loggedJSON(sc.Request().Context(), t, fields) //nolint:contextcheck // テスト内で組み立てた request の context を渡すため
			assert.NotContains(t, text, "raw-secret")
			assert.Contains(t, text, redaction.RedactedValue)
		})
	})
}

func Test_requestLog_buildResponseLogFields(t *testing.T) {
	t.Parallel()

	lf := logging.NewTestLogFieldBuilder(t)

	// 各サブテストは並列実行されるため、共有の *echo.Context を使うと Response() の
	// ステータス/ヘッダ書き込みが競合する。サブテストごとに専用の Context を生成する。
	newContext := func() *echo.Context {
		e := echo.New()
		ctx := context.Background()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/resp", nil)
		req.RemoteAddr = "5.6.7.8:9000"
		rec := httptest.NewRecorder()
		return e.NewContext(req, rec)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基本フィールドを返す（trace_id/span_idはLoggerがctxから注入する）", func(t *testing.T) {
			t.Parallel()

			c := newContext()
			expectedStatus := http.StatusCreated
			expectedRequestID := "req-123"
			expectedEventAt := time.Date(2026, time.July, 27, 12, 0, 0, 0, time.UTC)

			res := server.ResponseOf(c)
			require.NotNil(t, res)
			res.Status = expectedStatus
			c.Response().Header().Set("X-Request-ID", expectedRequestID)

			l := requestLog{c: c, res: res, lf: lf}
			fields := l.buildResponseLogFields(expectedEventAt, 150*time.Millisecond)

			assert.Contains(t, fields, logging.Int(logging.StatusKey, expectedStatus))
			assert.Contains(t, fields, logging.String(logging.RequestIDKey, expectedRequestID))
			assert.Contains(t, fields, logging.Time(logging.EventAtKey, expectedEventAt))
		})

		t.Run("秘匿対象のqueryはレスポンス側のURIでも値が置き換わる", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw-secret", nil)
			c := e.NewContext(req, httptest.NewRecorder())
			res := server.ResponseOf(c)
			require.NotNil(t, res)

			l := requestLog{c: c, res: res, lf: lf, red: redaction.New([]string{"ticket"})}
			fields := l.buildResponseLogFields(time.Now(), time.Millisecond)

			assert.Contains(t, fields, logging.String(logging.URIKey, "/v1/streams/s?ticket="+redaction.RedactedValue))
			text := loggedJSON(c.Request().Context(), t, fields)
			assert.NotContains(t, text, "raw-secret")
			assert.Contains(t, text, redaction.RedactedValue)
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
