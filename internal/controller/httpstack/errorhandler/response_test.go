package errorhandler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/controller/error/response"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_responseCommitted(t *testing.T) {
	t.Parallel()

	newCtx := func() *echo.Context {
		e := echo.New()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/committed", nil)
		return e.NewContext(req, httptest.NewRecorder())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未送出のレスポンスはfalseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, responseCommitted(newCtx()))
		})

		t.Run("送出済みのレスポンスはtrueを返す", func(t *testing.T) {
			t.Parallel()

			c := newCtx()
			c.Response().WriteHeader(http.StatusOK)

			assert.True(t, responseCommitted(c))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Echoのレスポンスへ辿れない場合は未送出として扱う", func(t *testing.T) {
			t.Parallel()

			c := newCtx()
			c.SetResponse(httptest.NewRecorder())

			assert.False(t, responseCommitted(c))
		})
	})
}

func Test_writeErrorResponse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステータスによらずCache-Controlにno-storeを付ける", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			he := &response.HTTPErrorResponse{
				Code: "GONE", Message: "m", RequestId: "rid",
				HTTPStatus: http.StatusGone,
			}

			require.NoError(t, writeErrorResponse(c, he, true))

			assert.Equal(t, http.StatusGone, rec.Code)
			assert.Equal(t, "no-store", rec.Header().Get(echo.HeaderCacheControl))
		})

		t.Run("HTTPErrorResponseがステータスとJSONボディとして書き出される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/err", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			he := &response.HTTPErrorResponse{
				Code:       "E_TEST",
				Message:    "test message",
				RequestId:  "req-xyz",
				HTTPStatus: http.StatusTeapot,
			}

			err := writeErrorResponse(c, he, true)
			require.NoError(t, err)

			assert.Equal(t, he.HTTPStatus, rec.Code)

			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

			assert.Equal(t, he.Code, got["code"])
			assert.Equal(t, he.Message, got["message"])
			assert.Equal(t, he.RequestId, got["requestId"])
		})

		t.Run("exposeDetailsがtrueの場合、detailsがwireに含まれる", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/err", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			he := &response.HTTPErrorResponse{
				Code: "E_TEST", Message: "m", RequestId: "r", Details: new([]string{"firstName"}),
				HTTPStatus: http.StatusUnprocessableEntity,
			}

			require.NoError(t, writeErrorResponse(c, he, true))

			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, []any{"firstName"}, got["details"])
			// resp 本体の details は温存され、ログ経路で使える
			require.NotNil(t, he.Details)
			assert.Equal(t, []string{"firstName"}, *he.Details)
		})

		t.Run("exposeDetailsがfalseの場合、wireからdetailsが落ちるがresp本体には残る", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/err", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			he := &response.HTTPErrorResponse{
				Code: "E_TEST", Message: "m", RequestId: "r", Details: new([]string{"firstName"}),
				HTTPStatus: http.StatusUnprocessableEntity,
			}

			require.NoError(t, writeErrorResponse(c, he, false))

			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			_, hasDetails := got["details"]
			assert.False(t, hasDetails)
			// wire だけ落とし、resp 本体(ログ用)は温存する
			require.NotNil(t, he.Details)
			assert.Equal(t, []string{"firstName"}, *he.Details)
		})
	})
}
