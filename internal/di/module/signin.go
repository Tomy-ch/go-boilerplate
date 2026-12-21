package module

import (
	"crypto/rand"

	"go-boilerplate/internal/config"
	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/infrastructure/auth/bff"
	"go-boilerplate/internal/infrastructure/auth/localsignin"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/idempotency"
	boundary "go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/internal/usecase/signin"
	"go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"go.uber.org/fx"
)

type signInParams struct {
	fx.In

	Local    *config.LocalSignInConfig
	Auth     *config.AuthConfig
	HTTP     httpclient.Client
	Verifier auth.Authenticator
	Clock    clock.Clock
	Tx       tx.Manager
	Claims   idempotency.Store
}

// ServeSignInModule は、サインインを結線し、ローカルで有効な場合のみ BFF 認証器と TLS リスナーを登録します。
func ServeSignInModule() fx.Option {
	return fx.Module("sign-in",
		provideHTTPClientProfiles(provideLocalSignInProfile),
		provideRequiredDownstreams(localsignin.RequiredDownstream),
		fx.Provide(
			provideSignInService,
			fx.Annotate(provideBFFScheme, fx.ResultTags(`group:"`+oapiauth.SchemeGroup+`,flatten"`)),
			fx.Annotate(provideSignInTLS, fx.ResultTags(`group:"`+hook.ProvisionerGroup+`,flatten"`)),
		),
	)
}

func provideSignInService(p signInParams) signin.Usecase {
	var provider boundary.Provider
	if p.Local.Enabled() {
		provider = localsignin.New(p.HTTP, p.Verifier, p.Clock, localsignin.Config{
			Issuer: p.Auth.Issuer(), TokenURL: p.Local.TokenURL(), FixtureInput: p.Local.FixtureInput(),
		})
	}
	return signin.New(provider, p.Clock, p.Tx, p.Claims, rand.Text)
}

func provideLocalSignInProfile(cfg *config.LocalSignInConfig) httpclient.DownstreamProfile {
	return localsignin.NewProfile(cfg.TokenURL(), cfg.IssuerHost())
}

func provideBFFScheme(cfg *config.LocalSignInConfig, clk clock.Clock) ([]oapiauth.SchemeAuthenticator, error) {
	if !cfg.Enabled() {
		return nil, nil
	}
	content, err := (fs.OS{}).ReadFile(cfg.BFFPublicKey())
	if err != nil {
		return nil, xerrors.Wrap(err, "read local sign-in BFF public key")
	}
	verifier, err := bff.New(content, clk)
	if err != nil {
		return nil, err
	}
	return []oapiauth.SchemeAuthenticator{oapiauth.NewBFF(verifier)}, nil
}

func provideSignInTLS(e *echo.Echo, cfg *config.LocalSignInConfig, srvCfg *config.ServerConfig, log logging.Logger) []hook.Provisioner {
	if !cfg.Enabled() {
		return nil
	}
	return []hook.Provisioner{hook.NewSignInTLS(e, cfg, srvCfg, log)}
}
