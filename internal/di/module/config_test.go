package module

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
)

func TestConfigModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した設定をそのまま供給する", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)

			var got config.Config
			app := fx.New(ConfigModule(cfg), fx.Populate(&got), fx.NopLogger)

			require.NoError(t, app.Err())
			assert.Equal(t, cfg, got)
		})

		t.Run("同じグラフの利用者が、受け取った設定へ丸ごと代入しても、別の利用者と元の設定には届かない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = 18080 })

			var other config.ServerConfig
			app := fx.New(
				ConfigModule(cfg),
				fx.Invoke(func(mine config.ServerConfig) {
					assert.Equal(t, 18080, mine.Port())
					mine = config.ServerConfig{}
					assert.Zero(t, mine.Port())
				}),
				fx.Invoke(func(got config.ServerConfig) { other = got }),
				fx.NopLogger,
			)

			require.NoError(t, app.Err())
			assert.Equal(t, 18080, other.Port())
			assert.Equal(t, 18080, config.NewServerConfig(cfg).Port())
		})

		t.Run("渡した設定の値が、全 SubConfig とタイムゾーンに届く", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.OS.Timezone = "America/New_York"
				in.App.Name = "given-app"
				in.Server.Port = 18080
				in.Metrics.Port = 16060
				in.Observability.OTLPProtocol = "given-protocol"
				in.Database.Name = "given-db"
				in.DBConnection.MaxConns = 77
				in.Security.XFrameOptions = "given-frame"
				in.SecureCookie.Domain = "given.example.com"
				in.Worker.Concurrency = 78
				in.ConsumerQueue.URL = "given-queue"
				in.Outbox.BatchSize = 79
				in.Auth.Issuer = "given-issuer"
				in.ObjectStorage.Bucket = "given-bucket"
				in.Realtime.Topic = "given-topic"
				in.Endpoint.JWKS = "given-jwks"
				in.LocalSignIn.FixtureInput = "given-fixture"
			})

			var (
				osCfg       config.OperatingSystemConfig
				appCfg      config.ApplicationConfig
				serverCfg   config.ServerConfig
				metricsCfg  config.MetricsConfig
				obsCfg      config.ObservabilityConfig
				dbCfg       config.DatabaseConfig
				dbConnCfg   config.DBConnectionConfig
				secCfg      config.SecurityConfig
				secCookie   config.SecureCookieConfig
				workerCfg   config.WorkerConfig
				queueCfg    config.ConsumerQueueConfig
				outboxCfg   config.OutboxConfig
				authCfg     config.AuthConfig
				storageCfg  config.ObjectStorageConfig
				realtimeCfg config.RealtimeConfig
				endpointCfg config.EndpointConfig
				signInCfg   config.LocalSignInConfig
				loc         *time.Location
			)

			app := fx.New(
				ConfigModule(cfg),
				fx.Populate(&osCfg, &appCfg, &serverCfg, &metricsCfg, &obsCfg, &dbCfg, &dbConnCfg, &secCfg, &secCookie,
					&workerCfg, &queueCfg, &outboxCfg, &authCfg, &storageCfg, &realtimeCfg, &endpointCfg, &signInCfg, &loc),
				fx.NopLogger,
			)
			require.NoError(t, app.Err())

			assert.Equal(t, "America/New_York", osCfg.TimeZone())
			assert.Equal(t, "given-app", appCfg.Name())
			assert.Equal(t, 18080, serverCfg.Port())
			assert.Equal(t, 16060, metricsCfg.Port())
			assert.Equal(t, "given-protocol", obsCfg.OTLPProtocol())
			assert.Equal(t, "given-db", dbCfg.DBName())
			assert.Equal(t, int32(77), dbConnCfg.MaxConns())
			assert.Equal(t, "given-frame", secCfg.XFrameOptions())
			assert.Equal(t, "given.example.com", secCookie.Domain())
			assert.Equal(t, 78, workerCfg.Concurrency())
			assert.Equal(t, "given-queue", queueCfg.URL())
			assert.Equal(t, 79, outboxCfg.BatchSize())
			assert.Equal(t, "given-issuer", authCfg.Issuer())
			assert.Equal(t, "given-bucket", storageCfg.Bucket())
			assert.Equal(t, "given-topic", realtimeCfg.Topic())
			assert.Equal(t, "given-jwks", endpointCfg.JWKS())
			assert.Equal(t, "given-fixture", signInCfg.FixtureInput())
			assert.Equal(t, "America/New_York", loc.String())
		})
	})
}
