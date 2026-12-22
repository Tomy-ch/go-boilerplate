package hook

import (
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
)

func TestNewSignInTLS(t *testing.T) {
	t.Parallel()
	appConfig := config.MockConfigForTest(t)
	listener := NewSignInTLS(echo.New(), config.NewLocalSignInConfig(appConfig), config.NewServerConfig(appConfig), logging.NewTestLogger(t))
	require.ErrorContains(t, listener.Provision(t.Context()), "invalid local sign-in TLS certificate or key")
	require.NoError(t, listener.Teardown(t.Context()))
}
