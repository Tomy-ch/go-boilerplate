package observability

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_statusError_Unwrap(t *testing.T) {
	t.Parallel()

	assert.Same(t, apperror.ErrNotFound, (&statusError{error: apperror.ErrNotFound}).Unwrap())
}

func Test_statusError_StatusCode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, http.StatusNotFound, (&statusError{status: http.StatusNotFound}).StatusCode())
}

func Test_statusError_ErrorType(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "*echo.HTTPError", (&statusError{error: echo.NewHTTPError(http.StatusTeapot, "")}).ErrorType())
}

func Test_withResponseStatus(t *testing.T) {
	t.Parallel()

	newContext := func(t *testing.T) *echo.Context {
		t.Helper()

		return echo.New().NewContext(
			httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), httptest.NewRecorder(),
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("echoの求めるステータスと応答が違えば応答のステータスを持たせる", func(t *testing.T) {
			t.Parallel()

			err := withResponseStatus(newContext(t), apperror.ErrNotFound)

			assert.Equal(t, http.StatusNotFound, echo.StatusCode(err))
			assert.Equal(t, apperror.ErrNotFound.Error(), err.Error())
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("エラーが無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, withResponseStatus(newContext(t), nil))
		})

		t.Run("ステータスが既に一致すればそのまま返す", func(t *testing.T) {
			t.Parallel()

			err := echo.NewHTTPError(http.StatusUnauthorized, "")

			assert.Same(t, err, withResponseStatus(newContext(t), err))
			assert.Same(t, apperror.ErrInternal, withResponseStatus(newContext(t), apperror.ErrInternal))
		})

		t.Run("応答が送信済みならそのまま返す", func(t *testing.T) {
			t.Parallel()

			c := newContext(t)
			require.NoError(t, c.NoContent(http.StatusOK))

			assert.Same(t, apperror.ErrNotFound, withResponseStatus(c, apperror.ErrNotFound))
		})
	})
}

func Test_withoutResponseStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("持たせたステータスを外して元のエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := &statusError{error: apperror.ErrNotFound, status: http.StatusNotFound}

			assert.Same(t, apperror.ErrNotFound, withoutResponseStatus(err))
		})

		t.Run("ステータスを持たせていないエラーとnilはそのまま返す", func(t *testing.T) {
			t.Parallel()

			err := xerrors.Wrap(apperror.ErrNotFound, "wrapped")

			assert.Same(t, err, withoutResponseStatus(err))
			require.NoError(t, withoutResponseStatus(nil))
		})
	})
}
