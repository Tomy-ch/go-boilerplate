package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/httpstack/idempotency"
	obs "go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/usecase/boundary/auth"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// strictHandlerFunc は、oapi-codegen が生成する StrictHandlerFunc と同じ形の型です。
type strictHandlerFunc = func(c *echo.Context, request any) (any, error)

func TestStrictMiddleware(t *testing.T) {
	t.Parallel()

	const (
		operationID = "GetExamples"
		parentSpan  = `1 "parent" kind=internal status=Unset:"" scope="testkit" trace=T1 parent=none` + "\n"
		strictSpan  = `1.1 "controller.observability.GetExamples" kind=internal status=Unset:"" ` +
			`scope="controller.observability" trace=T1 parent=1` + "\n"
	)
	setup := func(ctx context.Context, rec *testkit.SpanRecorder) *echo.Context {
		ctx, endParent := rec.StartSpan(ctx, "parent")
		endParent()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/examples?tag=a&tag=b%26c&empty=", nil)

		return echo.New().NewContext(req, httptest.NewRecorder())
	}
	traced := func(rec *testkit.SpanRecorder, next strictHandlerFunc) strictHandlerFunc {
		return StrictMiddleware[strictHandlerFunc](
			obs.NewTracerFactory(rec.TracerProvider()).Controller(),
		)(next, operationID)
	}
	spanOf := func(ctx context.Context, rec *testkit.SpanRecorder) string {
		_, spanID := testkit.SpanIDsOf(ctx)

		return rec.Relabel(spanID)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("operationIDを名前とするspanの中で後段を呼び、結果を返してRequestを戻す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			c := setup(t.Context(), rec)
			received := c.Request()

			res, err := traced(rec, func(c *echo.Context, request any) (any, error) {
				assert.Equal(t, "request", request)
				assert.Equal(t, "1.1", spanOf(c.Request().Context(), rec))
				assert.Equal(t, testkit.SpanState{Valid: true, Recording: true}, testkit.SpanStateOf(c.Request().Context()))

				return "response", nil
			})(c, "request")

			require.NoError(t, err)
			assert.Equal(t, "response", res)
			assert.Same(t, received, c.Request())
			assert.Equal(t, parentSpan+strictSpan, rec.Render())
		})

		t.Run("queryの値を後段の中でも後でも変えない", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			c := setup(t.Context(), rec)
			want := url.Values{"tag": {"a", "b&c"}, "empty": {""}}
			require.Equal(t, want, c.QueryParams())

			_, err := traced(rec, func(c *echo.Context, _ any) (any, error) {
				assert.Equal(t, want, c.QueryParams())

				return struct{}{}, nil
			})(c, nil)

			require.NoError(t, err)
			assert.Equal(t, want, c.QueryParams())
		})

		t.Run("期限と取り消しの原因を後段へ伝える", func(t *testing.T) {
			t.Parallel()

			deadline := time.Now().Add(time.Hour)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			ctx, cancelCause := context.WithCancelCause(ctx)
			rec := testkit.NewSpanRecorder(t)
			c := setup(ctx, rec)

			_, err := traced(rec, func(c *echo.Context, _ any) (any, error) {
				got, ok := c.Request().Context().Deadline()
				assert.True(t, ok)
				assert.Equal(t, deadline, got)
				require.NoError(t, c.Request().Context().Err())
				cancelCause(apperror.ErrUnavailable)

				return nil, context.Cause(c.Request().Context())
			})(c, nil)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("冪等性の内側に置けば、冪等性が渡したRequestに戻す", func(t *testing.T) {
			t.Parallel()

			ctx := ctxhelper.WithAuthn(t.Context())
			authn, err := auth.New("subject", "test", nil, nil)
			require.NoError(t, err)
			ctxhelper.SetAuthn(ctx, *authn)
			rec := testkit.NewSpanRecorder(t)
			c := setup(ctx, rec)
			c.Request().Header.Set("Idempotency-Key", "example-key")
			received := c.Request()
			var handed *http.Request
			inner := traced(rec, func(c *echo.Context, _ any) (any, error) {
				assert.Equal(t, "1.1", spanOf(c.Request().Context(), rec))

				return struct{}{}, nil
			})
			handler := idempotency.StrictMiddleware[strictHandlerFunc]()(func(c *echo.Context, request any) (any, error) {
				handed = c.Request()

				return inner(c, request)
			}, operationID)

			_, err = handler(c, struct{}{})

			require.NoError(t, err)
			assert.NotSame(t, received, handed)
			assert.Same(t, handed, c.Request())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後段のエラーを同じ値で返し、spanには記録せずRequestを戻す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			c := setup(t.Context(), rec)
			received := c.Request()

			_, err := traced(rec, func(*echo.Context, any) (any, error) { return nil, apperror.ErrNotFound })(c, nil)

			assert.Same(t, apperror.ErrNotFound, err)
			assert.Same(t, received, c.Request())
			assert.Equal(t, parentSpan+strictSpan, rec.Render())
		})

		t.Run("後段のpanicを同じ値で伝え、spanを終えてRequestを戻す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			c := setup(t.Context(), rec)
			received := c.Request()

			assert.PanicsWithValue(t, "synthetic panic", func() {
				_, _ = traced(rec, func(*echo.Context, any) (any, error) { panic("synthetic panic") })(c, nil)
			})

			assert.Same(t, received, c.Request())
			assert.Equal(t, parentSpan+strictSpan, rec.Render())
		})

		t.Run("冪等性の内側に置けば、キーの検証に落ちた要求でspanを作らない", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			c := setup(t.Context(), rec)
			c.Request().Header.Set("Idempotency-Key", "invalid key")

			_, err := idempotency.StrictMiddleware[strictHandlerFunc]()(
				traced(rec, func(*echo.Context, any) (any, error) {
					assert.Fail(t, "検証に落ちた要求で後段を呼んではならない")

					return struct{}{}, nil
				}), operationID,
			)(c, nil)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, parentSpan, rec.Render())
		})
	})
}
