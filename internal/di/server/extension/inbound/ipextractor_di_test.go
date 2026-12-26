package inbound

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/config"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_provideIPExtractorServeConfig(t *testing.T) {
	t.Parallel()

	newExtractor := func(t *testing.T, mode string) echo.IPExtractor {
		t.Helper()
		cfg := config.MockConfigForTest(t, func(in *config.Loader) {
			in.App.Mode = mode
			in.Security.CIDR = "198.51.100.0/24"
		})
		appCfg := config.NewApplicationConfig(cfg)
		secCfg := config.NewSecurityConfig(cfg)

		out := provideIPExtractorServeConfig(appCfg, secCfg)
		require.NotNil(t, out.SrvCfg.Config)
		assert.Equal(t, "ipextractor", out.SrvCfg.Name)

		e := &echo.Echo{}
		out.SrvCfg.Config(e)
		require.NotNil(t, e.IPExtractor)
		return e.IPExtractor
	}

	newReq := func() *http.Request {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.RemoteAddr = "198.51.100.7:1234"
		req.Header.Set(echo.HeaderXForwardedFor, "203.0.113.5")
		return req
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本番モードでは信頼プロキシ経由のXFFからIPを抽出する", func(t *testing.T) {
			t.Parallel()
			extractor := newExtractor(t, config.ProductionMode)
			assert.Equal(t, "203.0.113.5", extractor(newReq()))
		})

		t.Run("開発モードでは接続元IPを直接抽出しXFFを無視する", func(t *testing.T) {
			t.Parallel()
			extractor := newExtractor(t, config.DevelopmentMode)
			assert.Equal(t, "198.51.100.7", extractor(newReq()))
		})
	})
}
