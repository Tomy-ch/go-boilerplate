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
)

func TestConvertError(t *testing.T) {
	t.Parallel()

	contextOf := func(ctx context.Context) *echo.Context {
		return echo.New().NewContext(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), httptest.NewRecorder())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("deadline超過にErrUnavailableを加え元のエラーも残す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			err := ConvertError(contextOf(ctx), context.DeadlineExceeded)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("deadline超過でなければそのまま返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			assert.Same(t, apperror.ErrNotFound, ConvertError(contextOf(ctx), apperror.ErrNotFound))
		})

		t.Run("リクエストにdeadlineが無ければdeadline超過もそのまま返す", func(t *testing.T) {
			t.Parallel()

			err := ConvertError(contextOf(t.Context()), context.DeadlineExceeded)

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
