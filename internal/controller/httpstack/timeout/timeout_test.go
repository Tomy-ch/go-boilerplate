package timeout

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/pkg/xerrors"
)

func TestConvertError(t *testing.T) {
	t.Parallel()

	contextAfter := func(t *testing.T, ctx context.Context, path string) *echo.Context {
		t.Helper()

		c := echo.New().NewContext(httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil), httptest.NewRecorder())
		require.NoError(t, Middleware(time.Minute)(func(*echo.Context) error { return nil })(c))

		return c
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("deadline超過にErrUnavailableを加え元のエラーも残す", func(t *testing.T) {
			t.Parallel()

			err := ConvertError(contextAfter(t, t.Context(), "/"), context.DeadlineExceeded)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, http.StatusServiceUnavailable, response.NewHTTPErrorFromAppError(err).HTTPStatus)
		})

		t.Run("結果不明はHTTP 500のまま返す", func(t *testing.T) {
			t.Parallel()

			err := ConvertError(contextAfter(t, t.Context(), "/"), apperror.ErrOutcomeUnknown)

			assert.Same(t, apperror.ErrOutcomeUnknown, err)
			assert.Equal(t, http.StatusInternalServerError, response.NewHTTPErrorFromAppError(err).HTTPStatus)
		})

		t.Run("deadline超過を含む結果不明もHTTP 500のまま返す", func(t *testing.T) {
			t.Parallel()

			unknown := xerrors.Join(apperror.ErrOutcomeUnknown, context.DeadlineExceeded)

			err := ConvertError(contextAfter(t, t.Context(), "/"), unknown)

			assert.Same(t, unknown, err)
			assert.Equal(t, http.StatusInternalServerError, response.NewHTTPErrorFromAppError(err).HTTPStatus)
		})

		t.Run("deadline超過でなければそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Same(t, apperror.ErrNotFound, ConvertError(contextAfter(t, t.Context(), "/"), apperror.ErrNotFound))
		})

		t.Run("Middlewareが対象外としたリクエストでは上流のdeadlineがあってもそのまま返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			err := ConvertError(contextAfter(t, ctx, "/v1/streams/destination-1"), context.DeadlineExceeded)

			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	execPath := func(t *testing.T, path string, timeout time.Duration, handler echo.HandlerFunc) (int, error) {
		t.Helper()
		e := echo.New()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		err := Middleware(timeout)(handler)(c)
		return rec.Code, err
	}

	exec := func(t *testing.T, timeout time.Duration, handler echo.HandlerFunc) (int, error) {
		t.Helper()
		return execPath(t, "/", timeout, handler)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限内に完了するハンドラはそのまま通過する", func(t *testing.T) {
			t.Parallel()

			var deadlineSet bool
			code, err := exec(t, time.Second, func(c *echo.Context) error {
				_, deadlineSet = c.Request().Context().Deadline()
				return c.NoContent(http.StatusOK)
			})

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, code)
			assert.True(t, deadlineSet, "リクエスト context に deadline が設定されること")
		})

		t.Run("stream pathには deadline を設定せず素通しする", func(t *testing.T) {
			t.Parallel()

			var deadlineSet bool
			code, err := execPath(t, "/v1/streams/destination-1", time.Second, func(c *echo.Context) error {
				_, deadlineSet = c.Request().Context().Deadline()
				return c.NoContent(http.StatusOK)
			})

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, code)
			assert.False(t, deadlineSet, "SSE の接続が単一 budget で切られないこと")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限超過時はErrUnavailableにwrapして返す", func(t *testing.T) {
			t.Parallel()

			// ハンドラは deadline を尊重して ctx 完了後に返る。ContextTimeout が超過を検知し
			// ErrorHandler 経由で apperror.ErrUnavailable を返す。
			_, err := exec(t, 20*time.Millisecond, func(c *echo.Context) error {
				<-c.Request().Context().Done()
				return c.Request().Context().Err()
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("期限超過前に非タイムアウトエラーを返した場合は元のエラーを保持する", func(t *testing.T) {
			t.Parallel()

			_, err := exec(t, time.Second, func(*echo.Context) error {
				return apperror.ErrNotFound
			})

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}
