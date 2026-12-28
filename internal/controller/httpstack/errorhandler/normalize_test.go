package errorhandler

import (
	"net/http"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatusOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apperrorの分類に対応するステータスを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, http.StatusNotFound, StatusOf(apperror.ErrNotFound))
			assert.Equal(t, http.StatusServiceUnavailable, StatusOf(apperror.ErrUnavailable))
			assert.Equal(t, 499, StatusOf(apperror.ErrCanceled))
		})

		t.Run("echoのエラーは応答の表にあるステータスだけをそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, http.StatusUnauthorized, StatusOf(echo.ErrUnauthorized))
			assert.Equal(t, http.StatusInternalServerError, StatusOf(echo.ErrBadGateway))
		})

		t.Run("HTTPErrorResponseのステータスを返しRequestIdを書き換えない", func(t *testing.T) {
			t.Parallel()

			he := response.NewHTTPErrorFromAppError(apperror.ErrConflict)
			he.RequestId = "request-id"

			assert.Equal(t, http.StatusConflict, StatusOf(he))
			assert.Equal(t, "request-id", he.RequestId)
		})

		t.Run("エラー範囲外のHTTPErrorResponseは応答に使う正規化と同じステータスを返す", func(t *testing.T) {
			t.Parallel()

			he := &response.HTTPErrorResponse{HTTPStatus: http.StatusContinue, Internal: apperror.ErrValidation}
			he.RequestId = "request-id"

			assert.Equal(t, http.StatusUnprocessableEntity, StatusOf(he))
			assert.Equal(t, normalizeHTTPError(he, "other").HTTPStatus, StatusOf(he))
			assert.Equal(t, "request-id", he.RequestId)
		})
	})
}

func Test_resolveHTTPError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラー範囲のHTTPErrorResponseは同じ値を返す", func(t *testing.T) {
			t.Parallel()

			he := response.NewHTTPErrorFromAppError(apperror.ErrConflict)

			assert.Same(t, he, resolveHTTPError(he))
		})

		t.Run("エラー範囲外のHTTPErrorResponseはInternalから組み立て直しRequestIdを付けない", func(t *testing.T) {
			t.Parallel()

			he := &response.HTTPErrorResponse{HTTPStatus: http.StatusContinue, Internal: apperror.ErrValidation}

			assert.Equal(t, response.NewHTTPErrorFromAppError(apperror.ErrValidation), resolveHTTPError(he))
		})
	})
}

func Test_normalizeHTTPError(t *testing.T) {
	t.Parallel()

	expectedDetails := "expected details"
	expectedRequestID := "expected request ID"
	expectedInternal := xerrors.Wrap(apperror.ErrValidation, "expected internal error")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("AppErrorを直接渡した場合は対応するレスポンスを返す", func(t *testing.T) {
			t.Parallel()

			expected := response.NewHTTPErrorFromAppError(expectedInternal)
			expected.RequestId = expectedRequestID

			actual := normalizeHTTPError(expectedInternal, expectedRequestID)

			assert.Equal(t, http.StatusUnprocessableEntity, actual.HTTPStatus)
			assert.Equal(t, expected, actual)
		})

		t.Run("Meta付きAppErrorを渡した場合はDetailsが反映される", func(t *testing.T) {
			t.Parallel()

			joined := xerrors.Join(
				xerrors.Wrap(apperror.ErrValidation, "first name failed"),
				xerrors.Wrap(apperror.ErrValidation, "email failed"),
			)
			metaErr := apperror.WithDetails(joined, "firstName", "email")

			expected := response.NewHTTPErrorFromAppError(metaErr)
			expected.RequestId = expectedRequestID

			actual := normalizeHTTPError(metaErr, expectedRequestID)

			assert.Equal(t, http.StatusUnprocessableEntity, actual.HTTPStatus)
			require.NotNil(t, actual.Details)
			assert.Equal(t, []string{"firstName", "email"}, *actual.Details)
			assert.Equal(t, expected, actual)
		})

		t.Run("HTTPErrorResponseでステータスがエラー範囲外ならInternalを真として再正規化される", func(t *testing.T) {
			t.Parallel()

			expected := response.NewHTTPErrorFromAppError(
				expectedInternal,
				expectedDetails,
			)
			expected.RequestId = expectedRequestID

			unknownError := *expected
			unknownError.HTTPStatus = http.StatusContinue
			actual := normalizeHTTPError(&unknownError, expectedRequestID)

			assert.Equal(t, expected, actual)
		})

		t.Run("ステータスがエラー範囲外でDetailsがnilの場合、Internal由来のDetailsが温存される", func(t *testing.T) {
			t.Parallel()

			internalErr := apperror.WithDetails(xerrors.Wrap(apperror.ErrValidation, "invalid"), "firstName")
			unknownError := &response.HTTPErrorResponse{
				Code:       "E_RAW",
				Message:    "raw message",
				HTTPStatus: http.StatusContinue,
				Internal:   internalErr,
			}

			expected := response.NewHTTPErrorFromAppError(internalErr)
			expected.RequestId = expectedRequestID

			actual := normalizeHTTPError(unknownError, expectedRequestID)

			assert.Equal(t, http.StatusUnprocessableEntity, actual.HTTPStatus)
			require.NotNil(t, actual.Details)
			assert.Equal(t, []string{"firstName"}, *actual.Details)
			assert.Equal(t, expected, actual)
		})

		t.Run("response.HTTPErrorResponseを渡した場合_ステータスがエラー範囲ならそのまま返る", func(t *testing.T) {
			t.Parallel()

			he := &response.HTTPErrorResponse{
				Code:       "E_ERR",
				Message:    "err",
				Details:    nil,
				RequestId:  "",
				HTTPStatus: http.StatusBadRequest,
				Internal:   xerrors.New("inner"),
			}

			actual := normalizeHTTPError(he, expectedRequestID)

			// エラー範囲ステータスなら Code/Message/HTTPStatus は維持され、
			// RequestId は引数の値で確かに上書きされること（"" → expectedRequestID）を検証する。
			assert.Equal(t, expectedRequestID, actual.RequestId)
			assert.Equal(t, "E_ERR", actual.Code)
			assert.Equal(t, "err", actual.Message)
			assert.Equal(t, http.StatusBadRequest, actual.HTTPStatus)
		})

		t.Run("echo.HTTPErrorのエラー範囲はステータスに基づくレスポンスを返しInternalに文脈を保持する", func(t *testing.T) {
			t.Parallel()

			// Internal が nil の echo.HTTPError でも、文脈付き Internal が保持されること（回帰テスト）。
			echoErr := &echo.HTTPError{Code: http.StatusForbidden}

			expected := response.NewHTTPErrorFromStatus(echoErr.Code, nil)

			actual := normalizeHTTPError(echoErr, expectedRequestID)

			assert.Equal(t, http.StatusForbidden, actual.HTTPStatus)
			assert.Equal(t, expected.Code, actual.Code)
			assert.Equal(t, expected.Message, actual.Message)
			assert.Equal(t, expectedRequestID, actual.RequestId)
			require.Error(t, actual.Internal)
			assert.Contains(t, actual.Internal.Error(), "echo HTTP error")
		})

		t.Run("echo.HTTPErrorの非エラー範囲は内部エラーとして扱われる", func(t *testing.T) {
			t.Parallel()

			echoErr := &echo.HTTPError{Code: http.StatusContinue}

			expected := response.NewHTTPErrorFromStatus(echoErr.Code, nil)
			expected.RequestId = expectedRequestID
			expected.Internal = echoErr

			actual := normalizeHTTPError(echoErr, expectedRequestID)

			assert.Equal(t, http.StatusInternalServerError, actual.HTTPStatus)
			assert.Equal(t, expected, actual)
		})

		t.Run("nilエラーは内部サーバーエラーを返す", func(t *testing.T) {
			t.Parallel()

			actual := normalizeHTTPError(nil, expectedRequestID)
			expected := response.NewHTTPErrorFromAppError(nil)
			expected.RequestId = expectedRequestID

			assert.Equal(t, http.StatusInternalServerError, actual.HTTPStatus)
			assert.Equal(t, expected, actual)
		})

		t.Run("ドメイン語彙に該当しない素のエラーは内部サーバーエラー(500)を返す", func(t *testing.T) {
			t.Parallel()

			rawErr := xerrors.New("boom")

			actual := normalizeHTTPError(rawErr, expectedRequestID)

			assert.Equal(t, http.StatusInternalServerError, actual.HTTPStatus)
			assert.Equal(t, expectedRequestID, actual.RequestId)
		})

		t.Run("echo.HTTPErrorが通常エラーを内包する場合_statusベースで返却されInternalは非nilになる", func(t *testing.T) {
			t.Parallel()

			inner := xerrors.New("boom")
			echoErr := echo.NewHTTPError(http.StatusForbidden, "").Wrap(inner)

			actual := normalizeHTTPError(echoErr, expectedRequestID)
			expected := response.NewHTTPErrorFromStatus(http.StatusForbidden, nil)
			expected.RequestId = expectedRequestID

			assert.Equal(t, expected.HTTPStatus, actual.HTTPStatus)
			assert.Equal(t, expected.RequestId, actual.RequestId)
			require.Error(t, actual.Internal)
		})
	})
}

func Test_isErrorStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下限境界の400はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isErrorStatus(400))
		})

		t.Run("上限境界の599はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isErrorStatus(599))
		})

		t.Run("400未満の399はfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isErrorStatus(399))
		})

		t.Run("上限超過の600はfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isErrorStatus(600))
		})
	})
}
