package ipextractor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/config"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Echoに非nilのIPExtractorが設定される", func(t *testing.T) {
			t.Parallel()
			e := &echo.Echo{}
			cfg := config.MockConfigForTest(t)
			appCfg := config.NewApplicationConfig(cfg)
			secCfg := config.NewSecurityConfig(cfg)

			New(e, appCfg, secCfg)
			assert.NotNil(t, e.IPExtractor)
		})
	})
}

func Test_newIPExtractor(t *testing.T) {
	t.Parallel()

	const cidr = "198.51.100.0/24"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本番モードでは信頼プロキシ経由のXFFヘッダからIPを抽出する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.App.Mode = config.ProductionMode
				in.Security.CIDR = cidr
			})
			appCfg := config.NewApplicationConfig(cfg)
			secCfg := config.NewSecurityConfig(cfg)

			actual := newIPExtractor(appCfg, secCfg)
			require.NotNil(t, actual)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.RemoteAddr = "198.51.100.7:1234"
			req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.5")
			assert.Equal(t, "203.0.113.5", actual(req))
		})

		t.Run("本番モードで接続元が信頼 CIDR の外ならXFFを使わず接続元IPを採用する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.App.Mode = config.ProductionMode
				in.Security.CIDR = cidr
			})

			actual := newIPExtractor(config.NewApplicationConfig(cfg), config.NewSecurityConfig(cfg))
			require.NotNil(t, actual)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.RemoteAddr = "192.0.2.10:1234"
			req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.5")
			assert.Equal(t, "192.0.2.10", actual(req))
		})

		t.Run("開発モードでは接続元IPを直接抽出しXFFを無視する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.App.Mode = config.DevelopmentMode
				in.Security.CIDR = cidr
			})
			appCfg := config.NewApplicationConfig(cfg)
			secCfg := config.NewSecurityConfig(cfg)

			actual := newIPExtractor(appCfg, secCfg)
			require.NotNil(t, actual)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.RemoteAddr = "198.51.100.7:1234"
			req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.5")
			assert.Equal(t, "198.51.100.7", actual(req))
		})

		t.Run("モード未設定でも信頼プロキシ経由のXFFヘッダからIPを抽出する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.App.Mode = ""
				in.Security.CIDR = cidr
			})

			actual := newIPExtractor(config.NewApplicationConfig(cfg), config.NewSecurityConfig(cfg))
			require.NotNil(t, actual)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.RemoteAddr = "198.51.100.7:1234"
			req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.5")
			assert.Equal(t, "203.0.113.5", actual(req))
		})
	})
}
