package config_test

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"

	"go-boilerplate/internal/config"
)

type sharedValues struct {
	origins    []string
	algorithms []string
	secure     *bool
	cidr       *net.IPNet
}

func readSharedValues(cfg *config.Config) sharedValues {
	return sharedValues{
		origins:    config.NewSecurityConfig(cfg).AllowedOrigins(),
		algorithms: config.NewAuthConfig(cfg).AllowedAlgorithms(),
		secure:     config.NewSecureCookieConfig(cfg).Secure(),
		cidr:       config.NewSecurityConfig(cfg).CIDR(),
	}
}

func assertDefaultSharedValues(t *testing.T, got sharedValues) {
	t.Helper()

	assert.Equal(t, []string{"http://localhost", "https://example.com"}, got.origins)
	assert.Equal(t, []string{"RS256"}, got.algorithms)
	assert.Equal(t, new(true), got.secure)
	assert.Equal(t, "192.168.0.0/24", got.cidr.String())
}

func TestConfigIndependence(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("編集の関数が残した入力を後から書き換えても、作った設定にも次に作る設定にも届かない", func(t *testing.T) {
			t.Parallel()

			var kept *config.Loader
			cfg := config.MockConfigForTest(t, func(in *config.Loader) { kept = in })
			kept.Observability.TargetStatusCodes[0] = 299
			kept.Security.AllowedOrigins[0] = "https://changed.example"
			*kept.SecureCookie.Secure = false
			kept.Auth.AllowedAlgorithms[0] = "none"
			next := config.MockConfigForTest(t)

			assertDefaultSharedValues(t, readSharedValues(cfg))
			assert.True(t, config.NewObservabilityConfig(cfg).IsTargetStatusCode(400))
			assert.False(t, config.NewObservabilityConfig(cfg).IsTargetStatusCode(299))
			assertDefaultSharedValues(t, readSharedValues(next))
			assert.True(t, config.NewObservabilityConfig(next).IsTargetStatusCode(400))
			assert.False(t, config.NewObservabilityConfig(next).IsTargetStatusCode(299))
		})

		t.Run("取得した値を書き換えても、設定、取得済みの別の値、次に作る設定のどれにも届かない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			other := readSharedValues(cfg)

			mine := readSharedValues(cfg)
			mine.origins[0] = "https://changed.example"
			mine.algorithms[0] = "none"
			*mine.secure = false
			mine.cidr.IP[0] = 10
			mine.cidr.Mask[0] = 0

			assertDefaultSharedValues(t, other)
			assertDefaultSharedValues(t, readSharedValues(cfg))
			assertDefaultSharedValues(t, readSharedValues(config.MockConfigForTest(t)))
		})

		t.Run("入力の要素を別々に書き換えて作った 2 つの設定は、互いの値を持たない", func(t *testing.T) {
			t.Parallel()

			one := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Security.AllowedOrigins[0] = "https://one.example"
				in.Observability.TargetStatusCodes[0] = 418
			})
			two := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Security.AllowedOrigins[0] = "https://two.example"
				in.Observability.TargetStatusCodes[0] = 451
			})

			assert.Equal(t, "https://one.example", config.NewSecurityConfig(one).AllowedOrigins()[0])
			assert.True(t, config.NewObservabilityConfig(one).IsTargetStatusCode(418))
			assert.False(t, config.NewObservabilityConfig(one).IsTargetStatusCode(451))
			assert.Equal(t, "https://two.example", config.NewSecurityConfig(two).AllowedOrigins()[0])
			assert.True(t, config.NewObservabilityConfig(two).IsTargetStatusCode(451))
			assert.False(t, config.NewObservabilityConfig(two).IsTargetStatusCode(418))
		})

		t.Run("並列に実行しても、共有の既定値を書き換えない", func(t *testing.T) {
			t.Parallel()
			t.Cleanup(func() {
				after := config.MockConfigForTest(t)
				assertDefaultSharedValues(t, readSharedValues(after))
				assert.True(t, config.NewObservabilityConfig(after).IsTargetStatusCode(400))
			})

			check := func(name string, code int) {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					cfg := config.MockConfigForTest(t, func(in *config.Loader) {
						in.Observability.TargetStatusCodes[0] = code
						in.Auth.AllowedAlgorithms[0] = "ES256"
						*in.SecureCookie.Secure = false
					})

					assert.True(t, config.NewObservabilityConfig(cfg).IsTargetStatusCode(code))
					assert.False(t, config.NewObservabilityConfig(cfg).IsTargetStatusCode(400))
				})
			}
			check("418 へ書き換えた設定は 418 だけが加わる", 418)
			check("451 へ書き換えた設定は 451 だけが加わる", 451)
		})
	})
}
