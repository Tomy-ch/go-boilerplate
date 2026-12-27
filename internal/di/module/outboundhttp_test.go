package module

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/infrastructure/system"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
)

func newAppCfgForEnv(t *testing.T, env string) *config.ApplicationConfig {
	t.Helper()
	appCfg := config.NewApplicationConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.App.Env = env }))

	return appCfg
}

func Test_allowPrivateNetworkForEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("local / CI / Test / dast は private network を許可する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, allowPrivateNetworkForEnv(config.EnvLocal))
			assert.True(t, allowPrivateNetworkForEnv(config.EnvCI))
			assert.True(t, allowPrivateNetworkForEnv(config.EnvTest))
			assert.True(t, allowPrivateNetworkForEnv(config.EnvDast))
		})

		t.Run("dev / stg / prd および未知環境は許可しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, allowPrivateNetworkForEnv(config.EnvDevelopment))
			assert.False(t, allowPrivateNetworkForEnv(config.EnvStaging))
			assert.False(t, allowPrivateNetworkForEnv(config.EnvProduction))
			assert.False(t, allowPrivateNetworkForEnv(""))
		})
	})
}

func Test_provideOutboundHTTPClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env に応じて private 網宛ての可否が変わる", func(t *testing.T) {
			t.Parallel()
			// httptest は loopback（private）で待つ。計装なしの実 transport を使うのは、
			// テスト用の noop transport が全接続を許可する dial control を持ち、
			// 方針の違いが結果に出ないため。
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			transport := otelhttpclient.NewGuardedHTTPClientTransport(t)
			localErr := getWith(
				t,
				provideOutboundHTTPClient(transport, newAppCfgForEnv(t, config.EnvLocal)),
				srv.URL,
			)
			prdErr := getWith(
				t,
				provideOutboundHTTPClient(transport, newAppCfgForEnv(t, config.EnvProduction)),
				srv.URL,
			)

			require.NoError(t, localErr, "local で private 網宛てが拒否されている")
			require.True(t, otelhttpclient.IsDestinationBlocked(prdErr), "prd で private 網宛てが許可されており、env の方針が下流へ効いていない")
		})

		t.Run("社内を許可した下流と transport を共有しても、許可しない SDK 用の client は拒否する", func(t *testing.T) {
			t.Parallel()

			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)
			transport := otelhttpclient.NewGuardedHTTPClientTransport(t)
			profile := httpclient.DefaultProfile()
			profile.AllowPrivateNetwork = true
			downstream := httpclient.New(
				transport,
				clocktestkit.NewNoopSleeper(t),
				system.NewClock(),
				httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"internal": profile}),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)
			_, err := downstream.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "internal", srv.URL))
			require.NoError(t, err)

			err = getWith(t, provideOutboundHTTPClient(transport, newAppCfgForEnv(t, config.EnvProduction)), srv.URL)

			require.True(t, otelhttpclient.IsDestinationBlocked(err))
			assert.Equal(t, int32(1), hits.Load())
		})
	})
}

// getWith は、指定クライアントで url へ GET し、その結果のエラーだけを返します。
func getWith(t *testing.T, client *otelhttpclient.OutboundHTTPClient, url string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	return nil
}
