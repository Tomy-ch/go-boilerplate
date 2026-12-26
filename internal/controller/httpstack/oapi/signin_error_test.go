package oapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

func Test_setSignInRetryAfter(t *testing.T) {
	t.Parallel()
	e := echo.New()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/sign-ins", nil)
	w := httptest.NewRecorder()
	ctx := e.NewContext(req, w)
	setSignInRetryAfter(ctx, apperror.ErrTooManyRequests)
	assert.Empty(t, w.Header().Get("Retry-After"))
	setSignInRetryAfter(ctx, &signin.RateLimitError{Delay: 1500 * time.Millisecond})
	assert.Equal(t, "2", w.Header().Get("Retry-After"))
}
