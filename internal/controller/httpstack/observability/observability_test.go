package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/handler/testkit/testecho"
	"go-boilerplate/internal/controller/httpstack/timeout"
	obs "go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ミドルウェアが生成される", func(t *testing.T) {
			t.Parallel()

			mw := Middleware()
			assert.NotNil(t, mw)
		})

		t.Run("後段のエラーを同じ値で返す", func(t *testing.T) {
			t.Parallel()

			c := echo.New().NewContext(
				httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), httptest.NewRecorder(),
			)

			err := Middleware()(func(*echo.Context) error { return apperror.ErrNotFound })(c)

			assert.Same(t, apperror.ErrNotFound, err)
		})
	})
}

func TestPassthroughMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後段ハンドラへ素通しし200を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			e.Use(PassthroughMiddleware())
			e.GET("/", func(c *echo.Context) error {
				return c.NoContent(http.StatusOK)
			})

			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
		})
	})
}

func TestMiddleware_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未登録ルートは404を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			e.Use(Middleware())

			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNotFound, rec.Code)
		})

		t.Run("span属性にqueryの値を載せない", func(t *testing.T) { //nolint:paralleltest // otel の global provider を差し替えるため
			// 秘匿すべき資格情報（stream ticket）は query で運ばれる（ADR-0078）。ミドルウェアが記録する span 属性は
			// url.path までで url.query を持たないことを、属性名の許可リストではなく値の全走査で固定する
			// （upstream が属性を増やしても、生値が現れた時点で落ちる）。
			recorded := obs.InstallRecordingTracerProvider(t)

			e := echo.New()
			e.Use(Middleware())
			e.GET("/v1/streams/:destination", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw-secret-value", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			// 並行する別ケースの span が混ざりうるので、被験リクエストの span（url.path が一致するもの）に絞ってから走査する。
			values := obs.SpanAttributeValues(recorded(), "url.path", "/v1/streams/s")
			require.NotEmpty(t, values, "被験リクエストの span が記録されていない")
			for _, v := range values {
				assert.NotContains(t, v, "raw-secret-value")
			}
		})
	})
}

// TestMiddleware_ResponseStatus は、OTel の global を差し替えるため直列に実行します。
func TestMiddleware_ResponseStatus(t *testing.T) {
	type observed struct {
		code    int
		body    string
		span    string
		metrics []string
	}
	spanStatus := regexp.MustCompile(`http\.response\.status_code=INT64:"(\d+)"`)
	recorded := regexp.MustCompile(
		`(?m)^\S+ (http\.server\.\S+) .*\n  \{.*http\.response\.status_code=INT64:"(\d+)".*\} (count=\d+) `,
	)
	statusIn := func(t *testing.T, span string) string {
		t.Helper()

		found := spanStatus.FindAllStringSubmatch(span, -1)
		require.Len(t, found, 1)

		return found[0][1]
	}
	metricsOf := func(status string) []string {
		return []string{
			"http.server.request.body.size " + status + " count=1",
			"http.server.request.duration " + status + " count=1",
			"http.server.response.body.size " + status + " count=1",
		}
	}
	serve := func(t *testing.T, handler echo.HandlerFunc, pre ...echo.MiddlewareFunc) observed {
		t.Helper()

		spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
		spans.InstallGlobal(t, obs.NewTextMapPropagator())
		metrics.InstallGlobal(t)

		e := echo.New()
		testecho.NewEchoTestClient(t, e).WithAppErrorHandler()
		e.Pre(pre...)
		e.Use(Middleware())
		e.GET("/", handler)
		res := httptest.NewRecorder()
		e.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

		rendered := metrics.Render(t, "http.server.request.duration")
		found := recorded.FindAllStringSubmatch(rendered, -1)
		require.Len(t, found, strings.Count(rendered, "\n  {"))
		points := make([]string, len(found))
		for i, m := range found {
			points[i] = strings.Join(m[1:], " ")
		}

		return observed{code: res.Code, body: res.Body.String(), span: spans.Render(), metrics: points}
	}
	failWith := func(err error) echo.HandlerFunc { return func(*echo.Context) error { return err } }

	t.Run("正常系", func(t *testing.T) {
		t.Run("送信済みの応答の後のエラーは送ったステータスのまま失敗として記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, func(c *echo.Context) error {
				if err := c.String(http.StatusOK, "partial"); err != nil {
					return err
				}

				return apperror.ErrNotFound
			})

			assert.Equal(t, http.StatusOK, got.code)
			assert.Equal(t, "partial", got.body)
			assert.Equal(t, "200", statusIn(t, got.span))
			assert.Contains(t, got.span, " status=Error:")
			assert.Equal(t, metricsOf("200"), got.metrics)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("apperrorの4xxは応答のステータスで記録し失敗としない", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(apperror.ErrNotFound))

			assert.Equal(t, http.StatusNotFound, got.code)
			assert.Equal(t, "404", statusIn(t, got.span))
			assert.Contains(t, got.span, ` status=Unset:"" `)
			assert.Contains(t, got.span, `error.type=STRING:"*withstack.withStack"`)
			assert.Equal(t, metricsOf("404"), got.metrics)
		})

		t.Run("キャンセルは499で記録し失敗としない", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(apperror.ErrCanceled))

			assert.Equal(t, 499, got.code)
			assert.Equal(t, "499", statusIn(t, got.span))
			assert.Contains(t, got.span, ` status=Unset:"" `)
			assert.Contains(t, got.span, `error.type=STRING:"*withstack.withStack"`)
			assert.Equal(t, metricsOf("499"), got.metrics)
		})

		t.Run("apperrorの5xxは応答のステータスとエラーの文で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(apperror.ErrUnavailable))

			assert.Equal(t, http.StatusServiceUnavailable, got.code)
			assert.Equal(t, "503", statusIn(t, got.span))
			assert.Contains(t, got.span, ` status=Error:"service unavailable" `)
			assert.Equal(t, metricsOf("503"), got.metrics)
		})

		t.Run("HTTPErrorResponseはそのステータスで記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(response.NewHTTPErrorFromAppError(apperror.ErrValidation)))

			assert.Equal(t, http.StatusUnprocessableEntity, got.code)
			assert.Equal(t, "422", statusIn(t, got.span))
			assert.Contains(t, got.span, `error.type=STRING:"*response.HTTPErrorResponse"`)
			assert.Equal(t, metricsOf("422"), got.metrics)
		})

		t.Run("外側のtimeoutが503へ変えるdeadline超過も503で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(context.DeadlineExceeded), timeout.Middleware(time.Minute))

			assert.Equal(t, http.StatusServiceUnavailable, got.code)
			assert.Equal(t, "503", statusIn(t, got.span))
			assert.Contains(t, got.span, ` status=Error:"context deadline exceeded" `)
			assert.Contains(t, got.span, `error.type=STRING:"context.deadlineExceededError"`)
			assert.Equal(t, metricsOf("503"), got.metrics)
		})

		t.Run("deadline超過を含む結果不明は、外側のtimeoutがあっても500で返し500で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(xerrors.Join(apperror.ErrOutcomeUnknown, context.DeadlineExceeded)), timeout.Middleware(time.Minute))

			assert.Equal(t, http.StatusInternalServerError, got.code)
			assert.Equal(t, "500", statusIn(t, got.span))
			assert.Equal(t, metricsOf("500"), got.metrics)
		})

		t.Run("後段がdeadlineの無いcontextに差し替えてもdeadline超過を503で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, func(c *echo.Context) error {
				c.SetRequest(c.Request().WithContext(context.WithoutCancel(c.Request().Context())))

				return context.DeadlineExceeded
			}, timeout.Middleware(time.Minute))

			assert.Equal(t, http.StatusServiceUnavailable, got.code)
			assert.Equal(t, "503", statusIn(t, got.span))
			assert.Equal(t, metricsOf("503"), got.metrics)
		})

		t.Run("エラー範囲外のHTTPErrorResponseは組み立て直した応答のステータスで記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(&response.HTTPErrorResponse{
				HTTPStatus: http.StatusContinue, Internal: apperror.ErrValidation,
			}))

			assert.Equal(t, http.StatusUnprocessableEntity, got.code)
			assert.Equal(t, "422", statusIn(t, got.span))
			assert.Equal(t, metricsOf("422"), got.metrics)
		})

		t.Run("timeoutを登録していなければdeadline超過を500で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(context.DeadlineExceeded))

			assert.Equal(t, http.StatusInternalServerError, got.code)
			assert.Equal(t, "500", statusIn(t, got.span))
			assert.Equal(t, metricsOf("500"), got.metrics)
		})

		t.Run("応答の表に無いechoのステータスは実際に返す500で記録する", func(t *testing.T) {
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			got := serve(t, failWith(echo.ErrBadGateway))

			assert.Equal(t, http.StatusInternalServerError, got.code)
			assert.Equal(t, "500", statusIn(t, got.span))
			assert.Contains(t, got.span, `error.type=STRING:"*echo.httpError"`)
			assert.Equal(t, metricsOf("500"), got.metrics)
		})
	})
}
