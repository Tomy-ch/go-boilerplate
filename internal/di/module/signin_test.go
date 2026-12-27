package module

import (
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	cliserver "go-boilerplate/internal/cli/server"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/module/core"
	"go-boilerplate/internal/di/server"
	"go-boilerplate/internal/infrastructure/auth/localsignin"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/signin"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestServeSignInModule(t *testing.T) {
	t.Parallel()
	opts := append(commonDeps(),
		core.AuthnModule(), core.ValidatorModule(), core.RedactionModule(),
		core.SecurityCookieModule(), core.BasicAuthModule(), core.SkipperModule(),
		InfrastructureModule(), RealtimeAdapterModule(), UsecaseModule(),
		fx.Provide(provideRealtimeFanout, provideRevocationNotifier, provideAccessRevoker),
		server.MiddlewareModule(), server.Module(), server.HookModule(cliserver.NewStopGrace(time.Minute)),
		ServeSignInModule(), ControllerModule(),
	)
	validateGraph(t, opts...)
}

func Test_provideSignInService(t *testing.T) {
	t.Parallel()
	service := provideSignInService(signInParams{Local: &config.LocalSignInConfig{}})
	_, err := service.Start(t.Context(), signin.StartParams{})
	require.ErrorIs(t, err, apperror.ErrUnavailable)
}

func Test_provideLocalSignInProfile(t *testing.T) {
	t.Parallel()
	profile := provideLocalSignInProfile(&config.LocalSignInConfig{})
	assert.Equal(t, localsignin.RequiredDownstream(), profile.Name)
	assert.Equal(t, 1, profile.Profile.MaxAttempts)
}

func Test_provideBFFScheme(t *testing.T) {
	t.Parallel()
	schemes, err := provideBFFScheme(&config.LocalSignInConfig{}, nil)
	require.NoError(t, err)
	assert.Empty(t, schemes)
}

func Test_provideSignInTLS(t *testing.T) {
	t.Parallel()
	configRoot := config.MockConfigForTest(t)
	provisioners := provideSignInTLS(echo.New(), config.NewLocalSignInConfig(configRoot),
		config.NewServerConfig(configRoot), logging.NewTestLogger(t))
	assert.Empty(t, provisioners)
}
