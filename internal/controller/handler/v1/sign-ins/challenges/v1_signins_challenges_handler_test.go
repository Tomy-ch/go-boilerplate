package challenges

import (
	"net/http"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/challenges/gen"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBindHandler(t *testing.T) {
	t.Parallel()

	e := echo.New()
	BindHandler(e, observability.NewNoopTracerFactory(t), nil)
	routes := e.Router().Routes()
	require.Len(t, routes, 1)
	assert.Equal(t, "/v1/sign-ins/challenges", routes[0].Path)
	assert.Equal(t, http.MethodPost, routes[0].Method)
}

func Test_server_PostSignInChallenges(t *testing.T) {
	t.Parallel()

	handler := &server{tracer: observability.NewMockControllerLayerTracer(t)}
	res, err := handler.PostSignInChallenges(t.Context(), gen.PostSignInChallengesRequestObject{})
	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Nil(t, res)
}
