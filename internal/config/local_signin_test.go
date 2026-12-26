package config

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_validateLocalSignIn(t *testing.T) {
	t.Parallel()

	issuerKeysEndpoint := url.URL{Scheme: "http", Host: "mock_auth_server:4000", Path: "/default/jwks"}
	local := Loader{
		App:      Application{Env: EnvLocal, Mode: DevelopmentMode},
		Auth:     Auth{Issuer: "http://localhost:2014/default", Audience: "go-boilerplate-api", AllowedAlgorithms: []string{"RS256"}},
		Endpoint: Endpoint{JWKS: issuerKeysEndpoint.String()},
		LocalSignIn: localSignInEnv{
			Enabled: true, TLSCertificate: "server.pem", TLSKey: "server-key.pem",
			BFFPublicKey: "bff-public.pem", MockIssuerPort: 2014, FixtureInput: "test-input",
		},
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("埋め込みと実効環境とスロットが一致する場合は受け入れる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateLocalSignIn(local, EnvLocal))
		})

		t.Run("未設定なら環境を問わず受け入れる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateLocalSignIn(Loader{}, EnvDevelopment))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クラウド向けビルドの環境変数を上書きしても有効化できない", func(t *testing.T) {
			t.Parallel()
			err := validateLocalSignIn(local, EnvDevelopment)
			require.ErrorIs(t, err, ErrFailedToParseConfig)
		})

		t.Run("クラウドおよびCIやテストでの起動を拒否する", func(t *testing.T) {
			t.Parallel()
			check := func(name, environment string) {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					cfg := local
					cfg.App.Env = environment
					err := validateLocalSignIn(cfg, EnvLocal)
					require.ErrorIs(t, err, ErrFailedToParseConfig)
				})
			}
			check("dev", EnvDevelopment)
			check("stg", "stg")
			check("prd", "prd")
			check("ci", EnvCI)
			check("test", EnvTest)
			check("dast", EnvDast)
			check("空の環境", "")
			check("未知の環境", "unknown")
		})

		t.Run("誤ったポートやJWKSを有効化しない", func(t *testing.T) {
			t.Parallel()
			cfg := local
			cfg.LocalSignIn.MockIssuerPort = 2015
			err := validateLocalSignIn(cfg, EnvLocal)
			require.ErrorIs(t, err, ErrFailedToParseConfig)

			cfg = local
			cfg.Endpoint.JWKS = ""
			err = validateLocalSignIn(cfg, EnvLocal)
			require.ErrorIs(t, err, ErrFailedToParseConfig)
		})

		t.Run("鍵の指定漏れやproductionモードで有効化しない", func(t *testing.T) {
			t.Parallel()
			cfg := local
			cfg.LocalSignIn.BFFPublicKey = ""
			err := validateLocalSignIn(cfg, EnvLocal)
			require.ErrorIs(t, err, ErrFailedToParseConfig)

			cfg = local
			cfg.App.Mode = ProductionMode
			err = validateLocalSignIn(cfg, EnvLocal)
			require.ErrorIs(t, err, ErrFailedToParseConfig)
		})
	})
}

func Test_buildLocalSignInConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入力を保持し、ポートから issuer のホストとトークンの取得先を組み立てる", func(t *testing.T) {
			t.Parallel()
			opt := localSignInEnv{Enabled: true, TLSCertificate: "server.pem", MockIssuerPort: 2014}

			cfg := buildLocalSignInConfig(opt)

			assert.Equal(t, opt, cfg.env)
			assert.Equal(t, "localhost:2014", cfg.IssuerHost())
			parsed, err := url.Parse(cfg.TokenURL())
			require.NoError(t, err)
			assert.Equal(t, "mock_auth_server:4000", parsed.Host)
			assert.Equal(t, "/default/token", parsed.Path)
		})

		t.Run("未設定なら接続先も空のままにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, LocalSignInConfig{}, buildLocalSignInConfig(localSignInEnv{}))
		})
	})
}

func Test_mockIssuerHost(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポートを付けた localhost を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "localhost:2015", mockIssuerHost(2015))
		})
	})
}

func Test_mockAuthServerURL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンテナ間の認証サーバーのホストに、渡したパスを付ける", func(t *testing.T) {
			t.Parallel()
			parsed, err := url.Parse(mockAuthServerURL("/default/jwks"))
			require.NoError(t, err)
			assert.Equal(t, "http", parsed.Scheme)
			assert.Equal(t, "mock_auth_server:4000", parsed.Host)
			assert.Equal(t, "/default/jwks", parsed.Path)
		})
	})
}

func TestNewLocalSignInConfig(t *testing.T) {
	t.Parallel()
	cfg := Config{}
	assert.Same(t, &cfg.localSignIn, NewLocalSignInConfig(&cfg))
}

func TestLocalSignInConfig_Enabled(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{Enabled: true}}
	assert.True(t, cfg.Enabled())
	assert.False(t, (&LocalSignInConfig{}).Enabled())
}

func TestLocalSignInConfig_TLSCertificate(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{TLSCertificate: "server.pem"}}
	assert.Equal(t, "server.pem", cfg.TLSCertificate())
}

func TestLocalSignInConfig_TLSKey(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{TLSKey: "server-key.pem"}}
	assert.Equal(t, "server-key.pem", cfg.TLSKey())
}

func TestLocalSignInConfig_BFFPublicKey(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{BFFPublicKey: "public.pem"}}
	assert.Equal(t, "public.pem", cfg.BFFPublicKey())
}

func TestLocalSignInConfig_IssuerHost(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{issuerHost: "localhost:2014"}
	assert.Equal(t, "localhost:2014", cfg.IssuerHost())
	assert.Empty(t, (&LocalSignInConfig{}).IssuerHost())
}

func TestLocalSignInConfig_ListenAddress(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "127.0.0.1:8443", (&LocalSignInConfig{}).ListenAddress())
	container := LocalSignInConfig{env: localSignInEnv{ContainerListen: true}}
	assert.Equal(t, ":8443", container.ListenAddress())
}

func TestLocalSignInConfig_TokenURL(t *testing.T) {
	t.Parallel()
	endpoint := url.URL{Scheme: "http", Host: "mock.example.test", Path: "/default/token"}
	cfg := LocalSignInConfig{tokenURL: endpoint.String()}
	assert.Equal(t, endpoint.String(), cfg.TokenURL())
	assert.Empty(t, (&LocalSignInConfig{}).TokenURL())
}

func TestLocalSignInConfig_FixtureInput(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{FixtureInput: "fixture-input"}}
	assert.Equal(t, "fixture-input", cfg.FixtureInput())
}
