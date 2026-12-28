package redmetrics

import (
	"net/http"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

func Test_methodLabel(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準のメソッドはそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "GET", methodLabel(http.MethodGet))
			assert.Equal(t, "HEAD", methodLabel(http.MethodHead))
			assert.Equal(t, "POST", methodLabel(http.MethodPost))
			assert.Equal(t, "PUT", methodLabel(http.MethodPut))
			assert.Equal(t, "PATCH", methodLabel(http.MethodPatch))
			assert.Equal(t, "DELETE", methodLabel(http.MethodDelete))
			assert.Equal(t, "CONNECT", methodLabel(http.MethodConnect))
			assert.Equal(t, "OPTIONS", methodLabel(http.MethodOptions))
			assert.Equal(t, "TRACE", methodLabel(http.MethodTrace))
			assert.Equal(t, "QUERY", methodLabel(echo.QUERY))
		})

		t.Run("標準でないメソッドはotherにまとめる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "other", methodLabel("EXAMPLE"))
			assert.Equal(t, "other", methodLabel("get"))
			assert.Equal(t, "other", methodLabel(""))
		})
	})
}
