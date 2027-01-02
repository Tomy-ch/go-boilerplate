package redmetrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_redmetrics "go-boilerplate/internal/controller/httpstack/redmetrics/mock"
)

type serveCfg struct {
	registerPath string
	requestPath  string
	handler      echo.HandlerFunc
}

func serve(t *testing.T, rec Recorder, cfg serveCfg) {
	t.Helper()

	e := echo.New()
	e.Use(middleware.Recover(), Middleware(rec))
	if cfg.registerPath != "" {
		e.GET(cfg.registerPath, cfg.handler)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, cfg.requestPath, nil)
	res := httptest.NewRecorder()
	e.ServeHTTP(res, req)
}

func okHandler() echo.HandlerFunc {
	return func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	}
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("200応答でrequestが1件記録されstatus_classが2xxになる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			rec := mock_redmetrics.NewMockRecorder(ctrl)
			rec.EXPECT().Observe(http.MethodGet, "/users/:id", http.StatusOK, "2xx", gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				registerPath: "/users/:id",
				requestPath:  "/users/123",
				handler:      okHandler(),
			})
		})

		t.Run("query_stringはroute_labelに含まれない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			rec := mock_redmetrics.NewMockRecorder(ctrl)
			rec.EXPECT().Observe(gomock.Any(), "/users/:id", gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				registerPath: "/users/:id",
				requestPath:  "/users/123?token=secret",
				handler:      okHandler(),
			})
		})

		t.Run("複数回に分けて書いた応答は後段の終了までの時間で1件だけ記録される", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
				rec.EXPECT().Observe(http.MethodGet, "/chunked", http.StatusOK, "2xx", 3*time.Second).Times(1)

				serve(t, rec, serveCfg{
					registerPath: "/chunked",
					requestPath:  "/chunked",
					handler: func(c *echo.Context) error {
						for range 3 {
							_, err := c.Response().Write([]byte("chunk"))
							require.NoError(t, err)
							time.Sleep(time.Second)
						}
						return nil
					},
				})
			})
		})

		t.Run("本文の無い204応答も計測される", func(t *testing.T) {
			t.Parallel()

			rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			rec.EXPECT().Observe(http.MethodGet, "/no-content", http.StatusNoContent, "2xx", gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				registerPath: "/no-content",
				requestPath:  "/no-content",
				handler: func(c *echo.Context) error {
					return c.NoContent(http.StatusNoContent)
				},
			})
		})

		t.Run("route未一致の404ではrouteがunknownでstatus_classが4xxになる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			rec := mock_redmetrics.NewMockRecorder(ctrl)
			rec.EXPECT().Observe(gomock.Any(), routeUnknown, http.StatusNotFound, "4xx", gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				requestPath: "/no-such-path",
			})
		})

		t.Run("標準でないメソッドはotherとして計測される", func(t *testing.T) {
			t.Parallel()

			rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			rec.EXPECT().Observe(methodOther, "/users/:id", http.StatusMethodNotAllowed, "4xx", gomock.Any()).Times(1)
			e := echo.New()
			e.Use(Middleware(rec))
			e.GET("/users/:id", okHandler())

			e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "EXAMPLE", "/users/123", nil))
		})

		t.Run("運用系パスは計測対象外", func(t *testing.T) {
			t.Parallel()

			t.Run("/metricsは計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/metrics",
					requestPath:  "/metrics",
					handler:      okHandler(),
				})
			})

			t.Run("/healthは計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/health",
					requestPath:  "/health",
					handler:      okHandler(),
				})
			})

			t.Run("計測しない場合も後段のエラーをそのまま返す", func(t *testing.T) {
				t.Parallel()

				rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/health", nil)
				handler := Middleware(rec)(func(*echo.Context) error { return echo.ErrServiceUnavailable })

				require.Same(t, echo.ErrServiceUnavailable, handler(echo.New().NewContext(req, httptest.NewRecorder())))
			})

			t.Run("SSEとして確定した接続は計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/v1/streams/:destination",
					requestPath:  "/v1/streams/destination-1",
					handler: func(c *echo.Context) error {
						c.Response().Header().Set("Content-Type", "text/event-stream")
						c.Response().WriteHeader(http.StatusOK)

						return nil
					},
				})
			})

			t.Run("stream pathでも確定前の拒否は計測される", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)
				rec.EXPECT().
					Observe(http.MethodGet, "/v1/streams/:destination", http.StatusUnauthorized, "4xx", gomock.Any()).
					Times(1)

				serve(t, rec, serveCfg{
					registerPath: "/v1/streams/:destination",
					requestPath:  "/v1/streams/destination-1",
					handler: func(c *echo.Context) error {
						return c.JSON(http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED"})
					},
				})
			})

			t.Run("/healthzは計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/healthz",
					requestPath:  "/healthz",
					handler:      okHandler(),
				})
			})

			t.Run("/readyは計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/ready",
					requestPath:  "/ready",
					handler:      okHandler(),
				})
			})

			t.Run("/versionは計測されない", func(t *testing.T) {
				t.Parallel()

				ctrl := gomock.NewController(t)
				rec := mock_redmetrics.NewMockRecorder(ctrl)

				serve(t, rec, serveCfg{
					registerPath: "/version",
					requestPath:  "/version",
					handler:      okHandler(),
				})
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("500応答でstatus_classが5xxになる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			rec := mock_redmetrics.NewMockRecorder(ctrl)
			rec.EXPECT().Observe(http.MethodGet, "/boom", http.StatusInternalServerError, "5xx", gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				registerPath: "/boom",
				requestPath:  "/boom",
				handler: func(_ *echo.Context) error {
					return echo.NewHTTPError(http.StatusInternalServerError, "")
				},
			})
		})

		t.Run("書いた後のエラーは後段の終了時に送ったステータスで1件だけ記録される", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
				rec.EXPECT().Observe(http.MethodGet, "/partial", http.StatusOK, "2xx", time.Second).Times(1)

				serve(t, rec, serveCfg{
					registerPath: "/partial",
					requestPath:  "/partial",
					handler: func(c *echo.Context) error {
						require.NoError(t, c.String(http.StatusOK, "partial"))
						time.Sleep(time.Second)
						return echo.ErrInternalServerError
					},
				})
			})
		})

		t.Run("書く前のpanicは復帰後の500で1件だけ記録される", func(t *testing.T) {
			t.Parallel()

			rec := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			rec.EXPECT().Observe(http.MethodGet, "/panic", http.StatusInternalServerError, "5xx", gomock.Any()).Times(1)

			serve(t, rec, serveCfg{
				registerPath: "/panic",
				requestPath:  "/panic",
				handler:      func(*echo.Context) error { panic("boom") },
			})
		})

		t.Run("レスポンスを取り出せない場合は計測せず素通しする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			rec := mock_redmetrics.NewMockRecorder(ctrl)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/boom", nil)
			c := e.NewContext(req, httptest.NewRecorder())
			// Echo のレスポンスへ辿れないライタへ差し替える。
			c.SetResponse(httptest.NewRecorder())

			called := false
			handler := Middleware(rec)(func(_ *echo.Context) error {
				called = true
				return echo.ErrServiceUnavailable
			})

			require.Same(t, echo.ErrServiceUnavailable, handler(c))
			assert.True(t, called, "計測できなくても後続ハンドラは実行される")
		})
	})
}
