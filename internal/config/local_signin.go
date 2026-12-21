package config

import (
	"net/url"
	"slices"
	"strconv"

	"go-boilerplate/pkg/xerrors"
)

type localSignInEnv struct {
	Enabled         bool   `env:"ENABLED"          envDefault:"false"`
	ContainerListen bool   `env:"CONTAINER_LISTEN" envDefault:"false"`
	TLSCertificate  string `env:"TLS_CERT"         envDefault:""`
	TLSKey          string `env:"TLS_KEY"          envDefault:""`
	BFFPublicKey    string `env:"BFF_PUBLIC_KEY"   envDefault:""`
	MockIssuerPort  uint16 `env:"MOCK_ISSUER_PORT" envDefault:"0"`
	FixtureInput    string `env:"FIXTURE_INPUT"    envDefault:""`
}

// LocalSignInConfig は、開発専用サインインの起動設定です。
type LocalSignInConfig struct {
	env        localSignInEnv
	issuerHost string
	tokenURL   string
}

// NewLocalSignInConfig は、読み込み済みの開発専用サインイン設定を返します。
func NewLocalSignInConfig(cfg *Config) *LocalSignInConfig { return &cfg.localSignIn }

// Enabled は、開発専用サインインを有効にする設定かを返します。
func (c *LocalSignInConfig) Enabled() bool { return c.env.Enabled }

// TLSCertificate は、TLS 証明書のファイルパスを返します。
func (c *LocalSignInConfig) TLSCertificate() string { return c.env.TLSCertificate }

// TLSKey は、TLS 秘密鍵のファイルパスを返します。
func (c *LocalSignInConfig) TLSKey() string { return c.env.TLSKey }

// BFFPublicKey は、BFF 資格情報の検証鍵のファイルパスを返します。
func (c *LocalSignInConfig) BFFPublicKey() string { return c.env.BFFPublicKey }

// IssuerHost は、mock issuer のホストとポートを返します。無効時は空です。
func (c *LocalSignInConfig) IssuerHost() string { return c.issuerHost }

// TokenURL は、起動時に検証した mock issuer のトークンエンドポイントを返します。
func (c *LocalSignInConfig) TokenURL() string { return c.tokenURL }

// FixtureInput は、合成アカウントで使う開発用の入力を返します。
func (c *LocalSignInConfig) FixtureInput() string { return c.env.FixtureInput }

// ListenAddress は、専用 TLS リスナーの待ち受け先を返します。
func (c *LocalSignInConfig) ListenAddress() string {
	if c.env.ContainerListen {
		return ":8443"
	}
	return "127.0.0.1:8443"
}

func localSignInConfig(cfg Loader, embeddedEnv string) (LocalSignInConfig, error) {
	opt := cfg.LocalSignIn
	if opt == (localSignInEnv{}) {
		return LocalSignInConfig{}, nil
	}
	if embeddedEnv != EnvLocal || cfg.App.Env != EnvLocal || cfg.App.Mode != DevelopmentMode {
		return LocalSignInConfig{}, xerrors.Wrap(
			ErrFailedToParseConfig,
			"local sign-in requires embedded and effective local development configuration",
		)
	}
	if !opt.Enabled || opt.TLSCertificate == "" || opt.TLSKey == "" || opt.BFFPublicKey == "" ||
		opt.MockIssuerPort == 0 || opt.FixtureInput == "" {
		return LocalSignInConfig{}, xerrors.Wrap(ErrFailedToParseConfig, "incomplete local sign-in configuration")
	}
	host := "localhost:" + strconv.Itoa(int(opt.MockIssuerPort))
	issuer := url.URL{Scheme: "http", Host: host, Path: "/default"}
	mockEndpoint := url.URL{Scheme: "http", Host: "mock_auth_server:4000", Path: "/default/jwks"}
	if cfg.Auth.Issuer != issuer.String() || cfg.Endpoint.JWKS != mockEndpoint.String() ||
		cfg.Auth.Audience != "go-boilerplate-api" || !slices.Equal(cfg.Auth.AllowedAlgorithms, []string{"RS256"}) {
		return LocalSignInConfig{}, xerrors.Wrap(ErrFailedToParseConfig, "local sign-in mock issuer settings do not match the local slot")
	}
	mockEndpoint.Path = "/default/token"
	return LocalSignInConfig{env: opt, issuerHost: host, tokenURL: mockEndpoint.String()}, nil
}
