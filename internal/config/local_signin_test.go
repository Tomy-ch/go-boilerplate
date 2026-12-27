package config

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func localSignInLoader() Loader {
	issuerKeysEndpoint := url.URL{Scheme: "http", Host: "mock_auth_server:4000", Path: "/default/jwks"}
	return Loader{
		App:      applicationEnv{Env: EnvLocal, Mode: DevelopmentMode},
		Auth:     authEnv{Issuer: "http://localhost:2014/default", Audience: "go-boilerplate-api", AllowedAlgorithms: []string{"RS256"}},
		Endpoint: endpointEnv{JWKS: issuerKeysEndpoint.String()},
		LocalSignIn: localSignInEnv{
			Enabled: true, ContainerListen: true, TLSCertificate: "server.pem", TLSKey: "server-key.pem",
			BFFPublicKey: "bff-public.pem", MockIssuerPort: 2014, FixtureInput: "test-input",
		},
	}
}

func Test_validateLocalSignIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("埋め込みと実効環境とスロットが一致する場合は受け入れる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateLocalSignIn(localSignInLoader(), EnvLocal))
		})

		t.Run("未設定なら、埋め込み環境がlocalでなくても受け入れる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateLocalSignIn(Loader{}, EnvDevelopment))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クラウド向けビルドの環境変数を上書きしても有効化できない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, validateLocalSignIn(localSignInLoader(), EnvDevelopment), ErrFailedToParseConfig)
		})

		reject := func(name string, edit func(*Loader)) {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				in := localSignInLoader()
				edit(&in)
				require.ErrorIs(t, validateLocalSignIn(in, EnvLocal), ErrFailedToParseConfig)
			})
		}

		reject("実効環境がdevなら拒否する", func(in *Loader) { in.App.Env = EnvDevelopment })
		reject("実効環境がstgなら拒否する", func(in *Loader) { in.App.Env = "stg" })
		reject("実効環境がprdなら拒否する", func(in *Loader) { in.App.Env = "prd" })
		reject("実効環境がciなら拒否する", func(in *Loader) { in.App.Env = EnvCI })
		reject("実効環境がtestなら拒否する", func(in *Loader) { in.App.Env = EnvTest })
		reject("実効環境がdastなら拒否する", func(in *Loader) { in.App.Env = EnvDast })
		reject("実効環境が空なら拒否する", func(in *Loader) { in.App.Env = "" })
		reject("実効環境が未知なら拒否する", func(in *Loader) { in.App.Env = "unknown" })
		reject("productionモードなら拒否する", func(in *Loader) { in.App.Mode = ProductionMode })

		reject("他の項目があっても有効化の指定が無ければ拒否する", func(in *Loader) { in.LocalSignIn.Enabled = false })
		reject("TLS証明書が無ければ拒否する", func(in *Loader) { in.LocalSignIn.TLSCertificate = "" })
		reject("TLS秘密鍵が無ければ拒否する", func(in *Loader) { in.LocalSignIn.TLSKey = "" })
		reject("BFFの検証鍵が無ければ拒否する", func(in *Loader) { in.LocalSignIn.BFFPublicKey = "" })
		reject("開発用の入力が無ければ拒否する", func(in *Loader) { in.LocalSignIn.FixtureInput = "" })
		reject("issuerのポートが0なら、issuerが同じポートでも拒否する", func(in *Loader) {
			in.LocalSignIn.MockIssuerPort = 0
			in.Auth.Issuer = "http://localhost:0/default"
		})

		reject("issuerのポートがスロットと違えば拒否する", func(in *Loader) { in.LocalSignIn.MockIssuerPort = 2015 })
		reject("JWKSの取得先が違えば拒否する", func(in *Loader) { in.Endpoint.JWKS = "" })
		reject("audienceが違えば拒否する", func(in *Loader) { in.Auth.Audience = "another-api" })
		reject("RS256以外の署名アルゴリズムも許可していれば拒否する", func(in *Loader) {
			in.Auth.AllowedAlgorithms = []string{"RS256", "HS256"}
		})
	})
}

func Test_buildLocalSignInConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入力の各項目を保持し、issuer のホストと固定のトークン取得先を返す", func(t *testing.T) {
			t.Parallel()

			cfg := buildLocalSignInConfig(localSignInLoader().LocalSignIn)

			assert.True(t, cfg.Enabled())
			assert.Equal(t, "server.pem", cfg.TLSCertificate())
			assert.Equal(t, "server-key.pem", cfg.TLSKey())
			assert.Equal(t, "bff-public.pem", cfg.BFFPublicKey())
			assert.Equal(t, "test-input", cfg.FixtureInput())
			assert.Equal(t, ":8443", cfg.ListenAddress())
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
	cfg := Config{localSignIn: LocalSignInConfig{issuerHost: "localhost:2014"}}
	assert.Equal(t, cfg.localSignIn, NewLocalSignInConfig(cfg))
}

func TestLocalSignInConfig_Enabled(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{Enabled: true}}
	assert.True(t, cfg.Enabled())
	assert.False(t, (LocalSignInConfig{}).Enabled())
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
	assert.Empty(t, (LocalSignInConfig{}).IssuerHost())
}

func TestLocalSignInConfig_ListenAddress(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "127.0.0.1:8443", (LocalSignInConfig{}).ListenAddress())
	container := LocalSignInConfig{env: localSignInEnv{ContainerListen: true}}
	assert.Equal(t, ":8443", container.ListenAddress())
}

func TestLocalSignInConfig_TokenURL(t *testing.T) {
	t.Parallel()
	endpoint := url.URL{Scheme: "http", Host: "mock.example.test", Path: "/default/token"}
	cfg := LocalSignInConfig{tokenURL: endpoint.String()}
	assert.Equal(t, endpoint.String(), cfg.TokenURL())
	assert.Empty(t, (LocalSignInConfig{}).TokenURL())
}

func TestLocalSignInConfig_FixtureInput(t *testing.T) {
	t.Parallel()
	cfg := LocalSignInConfig{env: localSignInEnv{FixtureInput: "fixture-input"}}
	assert.Equal(t, "fixture-input", cfg.FixtureInput())
}
