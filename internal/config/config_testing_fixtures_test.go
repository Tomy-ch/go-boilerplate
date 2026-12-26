package config

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMockConfigForTest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("MockConfigForTest は、テスト用の Config を返す", func(t *testing.T) {
			t.Parallel()
			//nolint:dupl // Config の全フィールドを網羅比較するための構造体リテラルであり、production 側期待値との重複は不可避
			expected := &Config{
				os: OperatingSystemConfig{
					timezone: expectedOSTimeZone,
				},
				app: ApplicationConfig{
					env:             expectedApplicationEnv,
					name:            expectedApplicationName,
					mode:            expectedApplicationMode,
					logLevel:        expectedApplicationLogLevel,
					shutdownTimeout: expectedAppShutdownTimeout,
				},
				server: ServerConfig{
					host:              expectedServerHost,
					port:              expectedServerPort,
					readHeaderTimeout: expectedServerReadHeaderTimeout,
					readTimeout:       expectedServerReadTimeout,
					writeTimeout:      expectedServerWriteTimeout,
					idleTimeout:       expectedServerIdleTimeout,
					bodyLimitMB:       expectedServerBodyLimitMB,
					requestTimeout:    expectedServerRequestTimeout,
				},
				metrics: MetricsConfig{
					host:     expectedMetricsHost,
					port:     expectedMetricsPort,
					userName: expectedMetricsUserName,
					password: expectedMetricsPassword,
				},
				observability: ObservabilityConfig{
					tracesExporter:      expectedObservabilityTracesExporter,
					metricsExporter:     expectedObservabilityMetricsExporter,
					logsExporter:        expectedObservabilityLogsExporter,
					otlpProtocol:        expectedObservabilityOTLPProtocol,
					maskedDBQueryArgs:   expectedObservabilityMaskedDBQueryArgs,
					targetStatusCodeSet: expectedObservabilityTargetStatusCodeSet,
				},
				database: DatabaseConfig{
					host:                   expectedDBHost,
					port:                   expectedDBPort,
					user:                   expectedDBUser,
					password:               expectedDBPassword,
					name:                   expectedDBName,
					sslMode:                expectedDBSSLMode,
					pingTimeout:            expectedDBPingTimeout,
					slowQueryWarnThreshold: expectedDBSlowQueryWarnThreshold,
					statementTimeout:       expectedDBStatementTimeout,
					lockTimeout:            expectedDBLockTimeout,
					txMaxRetries:           expectedDBTxMaxRetries,
					txRetryBaseBackoff:     expectedDBTxRetryBaseBackoff,
					txRetryMaxBackoff:      expectedDBTxRetryMaxBackoff,
				},
				dbconnection: DBConnectionConfig{
					maxConns:    expectedDBMaxConnsInt32,
					minConns:    expectedDBMinConnsInt32,
					maxLifetime: expectedDBMaxLifetime,
					maxIdleTime: expectedDBMaxIdleTime,
				},
				security: SecurityConfig{
					allowedOrigins:            strings.Split(expectedAllowedOrigins, ","),
					cidr:                      expectedCIDR,
					contentTypeNosniff:        expectedContentTypeNosniff,
					xFrameOptions:             expectedXFrameOptions,
					hstsMaxAge:                expectedHSTSMaxAge,
					hstsExcludeSubdomains:     expectedHSTSExcludeSubdomains,
					hstsPreloadEnabled:        expectedHSTSPreloadEnabled,
					referrerPolicy:            expectedReferrerPolicy,
					crossOriginResourcePolicy: expectedCrossOriginResourcePolicy,
				},
				secureCookie: SecureCookieConfig{
					secure:   expectedSecureCookieSecure,
					sameSite: expectedSecureCookieSameSite,
					domain:   expectedSecureCookieDomain,
				},
				worker: WorkerConfig{
					concurrency:               expectedWorkerConcurrency,
					maxInFlight:               expectedWorkerMaxInFlight,
					batchSize:                 expectedWorkerBatchSize,
					extendInterval:            expectedWorkerExtendInterval,
					drainTimeout:              expectedWorkerDrainTimeout,
					receiveCountWarnThreshold: expectedWorkerReceiveCountWarnThreshold,
					circuitFailureThreshold:   expectedWorkerCircuitFailureThreshold,
					circuitOpenBackoffInitial: expectedWorkerCircuitOpenBackoffInitial,
					circuitOpenBackoffMax:     expectedWorkerCircuitOpenBackoffMax,
					circuitHalfOpenProbe:      expectedWorkerCircuitHalfOpenProbe,
					healthListenAddr:          expectedWorkerHealthListenAddr,
					progressStaleAfter:        expectedWorkerProgressStaleAfter,
					nackBackoffInitial:        expectedWorkerNackBackoffInitial,
					nackBackoffMax:            expectedWorkerNackBackoffMax,
				},
				consumerQueue: ConsumerQueueConfig{
					region:            expectedConsumerQueueRegion,
					url:               expectedConsumerQueueURL,
					dlqURL:            expectedConsumerQueueDLQURL,
					accessKeyID:       expectedConsumerQueueAccessKeyID,
					secretAccessKey:   expectedConsumerQueueSecretAccessKey,
					maxMessages:       expectedConsumerQueueMaxMessagesInt32,
					waitTimeSeconds:   expectedConsumerQueueWaitTimeSecondsInt32,
					visibilityTimeout: expectedConsumerQueueVisibilityTimeoutInt32,
				},
				outbox: OutboxConfig{
					publisher:            expectedOutboxPublisher,
					pollInterval:         expectedOutboxPollInterval,
					errorBackoff:         expectedOutboxErrorBackoff,
					batchSize:            expectedOutboxBatchSize,
					queueRegion:          expectedOutboxQueueRegion,
					queueURL:             expectedOutboxQueueURL,
					queueAccessKeyID:     expectedOutboxQueueAccessKeyID,
					queueSecretAccessKey: expectedOutboxQueueSecretAccessKey,
				},
				auth: AuthConfig{
					issuer:             expectedAuthIssuer,
					audience:           expectedAuthAudience,
					allowedAlgorithms:  expectedAuthAllowedAlgorithms,
					clockSkew:          expectedAuthClockSkew,
					jwksCacheTTL:       expectedAuthJWKSCacheTTL,
					discoveryTTL:       expectedAuthDiscoveryTTL,
					unknownKidCooldown: expectedAuthUnknownKidCooldown,
				},
				objectStorage: ObjectStorageConfig{
					region:          expectedObjectStorageRegion,
					bucket:          expectedObjectStorageBucket,
					accessKeyID:     expectedObjectStorageAccessKeyID,
					secretAccessKey: expectedObjectStorageSecretAccessKey,
					usePathStyle:    expectedObjectStorageUsePathStyle,
					maxUploadBytes:  expectedObjectStorageMaxUploadBytes,
				},
				realtime: RealtimeConfig{
					region:            expectedRealtimeRegion,
					tableSuffix:       expectedRealtimeTableSuffix,
					topic:             expectedRealtimeTopic,
					queuePrefix:       expectedRealtimeQueuePrefix,
					dlq:               expectedRealtimeDLQ,
					accessKeyID:       expectedRealtimeAccessKeyID,
					secretAccessKey:   expectedRealtimeSecretAccessKey,
					maxConnections:    expectedRealtimeMaxConnections,
					replayConcurrency: expectedRealtimeReplayConcurrency,
				},
				endpoint: EndpointConfig{
					otlp:           expectedEndpointOTLP,
					jwks:           expectedEndpointJWKS,
					objectStorage:  expectedEndpointObjectStorage,
					realtime:       expectedEndpointRealtime,
					realtimePubSub: expectedEndpointRealtimePubSub,
					outbox:         expectedEndpointOutbox,
					outboxQueue:    expectedEndpointOutboxQueue,
					consumerQueue:  expectedEndpointConsumerQueue,
					// sample-api:begin
					exchangeRate: expectedEndpointExchangeRate,
					// sample-api:end
				},
			}

			actual := MockConfigForTest(t)

			assert.Equal(t, expected, actual)
		})

		t.Run("コネクションプールの最小接続数は 0 で、生成直後の一斉確立が起きない", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, NewDBConnectionConfig(MockConfigForTest(t)).MinConns())
		})

		t.Run("編集の関数を渡した順に適用し、触れていない項目は既定値のまま残す", func(t *testing.T) {
			t.Parallel()

			cfg := MockConfigForTest(
				t,
				func(in *Loader) { in.Outbox.BatchSize = 7; in.Server.Port = 1 },
				func(in *Loader) { in.Server.Port = 0 },
			)

			assert.Equal(t, 7, NewOutboxConfig(cfg).BatchSize())
			assert.Zero(t, NewServerConfig(cfg).Port())
			assert.Equal(t, expectedServerHost, NewServerConfig(cfg).Host())
		})

		t.Run("開発専用サインインの入力は、実行環境によらず設定へ届く", func(t *testing.T) {
			t.Parallel()

			cfg := MockConfigForTest(t, func(in *Loader) {
				in.LocalSignIn.Enabled = true
				in.LocalSignIn.MockIssuerPort = 2014
			})

			assert.True(t, NewLocalSignInConfig(cfg).Enabled())
			assert.Equal(t, "localhost:2014", NewLocalSignInConfig(cfg).IssuerHost())
		})

		t.Run("編集の関数が残した入力を後から書き換えても、設定は変わらない", func(t *testing.T) {
			t.Parallel()

			var kept *Loader
			cfg := MockConfigForTest(t, func(in *Loader) { kept = in })
			kept.Server.Port = 1
			kept.Observability.TargetStatusCodes[0] = 299
			kept.Security.AllowedOrigins[0] = "https://changed.example"
			*kept.SecureCookie.Secure = false
			kept.Auth.AllowedAlgorithms[0] = "none"

			assert.Equal(t, MockConfigForTest(t), cfg)
		})

		t.Run("取得した値を書き換えても、同じ設定にも次に作る設定にも届かない", func(t *testing.T) {
			t.Parallel()

			cfg := MockConfigForTest(t)
			NewSecurityConfig(cfg).AllowedOrigins()[0] = "https://changed.example"
			NewAuthConfig(cfg).AllowedAlgorithms()[0] = "none"
			*NewSecureCookieConfig(cfg).Secure() = false
			cidr := NewSecurityConfig(cfg).CIDR()
			cidr.IP[0] = 10
			cidr.Mask[0] = 0

			for _, got := range []*Config{cfg, MockConfigForTest(t)} {
				assert.Equal(t, strings.Split(expectedAllowedOrigins, ","), NewSecurityConfig(got).AllowedOrigins())
				assert.Equal(t, []string{"RS256"}, NewAuthConfig(got).AllowedAlgorithms())
				assert.Equal(t, new(true), NewSecureCookieConfig(got).Secure())
				assert.Equal(t, expectedCIDRStr, NewSecurityConfig(got).CIDR().String())
			}
		})

		t.Run("並列に作る設定は、入力の要素を直接書き換えても混ざらない", func(t *testing.T) {
			t.Parallel()

			check := func(name, origin string, code int) {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					cfg := MockConfigForTest(t, func(in *Loader) {
						in.Security.AllowedOrigins[0] = origin
						in.Observability.TargetStatusCodes[0] = code
					})

					assert.Equal(t, origin, NewSecurityConfig(cfg).AllowedOrigins()[0])
					assert.True(t, NewObservabilityConfig(cfg).IsTargetStatusCode(code))
					assert.False(t, NewObservabilityConfig(cfg).IsTargetStatusCode(expectedObservabilityTargetStatusCodes[0]))
				})
			}
			check("一方の設定", "https://one.example", 418)
			check("もう一方の設定", "https://two.example", 451)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("編集した CIDR が解析できなければ、その場でテストを失敗させる", func(t *testing.T) {
			t.Parallel()

			tb := &stoppableTB{TB: t}
			returned := false
			done := make(chan struct{})
			go func() {
				defer close(done)
				MockConfigForTest(tb, func(in *Loader) { in.Security.CIDR = "invalid_cidr" })
				returned = true
			}()
			<-done

			assert.True(t, tb.stopped)
			assert.False(t, returned)
		})
	})
}

type stoppableTB struct {
	testing.TB

	stopped bool
}

func (*stoppableTB) Helper() {}

func (*stoppableTB) Errorf(string, ...any) {}

func (tb *stoppableTB) FailNow() {
	tb.stopped = true
	runtime.Goexit()
}

func Test_mockLoader(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mockLoader は、テスト用の Loader を返す", func(t *testing.T) {
			t.Parallel()
			expected := Loader{
				OS: OperatingSystem{
					Timezone: expectedOSTimeZone,
				},
				App: Application{
					Env:             expectedApplicationEnv,
					Name:            expectedApplicationName,
					Mode:            expectedApplicationMode,
					LogLevel:        expectedApplicationLogLevel,
					ShutdownTimeout: expectedAppShutdownTimeout,
				},
				Server: Server{
					Host:              expectedServerHost,
					Port:              expectedServerPort,
					ReadHeaderTimeout: expectedServerReadHeaderTimeout,
					ReadTimeout:       expectedServerReadTimeout,
					WriteTimeout:      expectedServerWriteTimeout,
					IdleTimeout:       expectedServerIdleTimeout,
					BodyLimitMB:       expectedServerBodyLimitMB,
					RequestTimeout:    expectedServerRequestTimeout,
				},
				Worker: Worker{
					Concurrency:               expectedWorkerConcurrency,
					MaxInFlight:               expectedWorkerMaxInFlight,
					BatchSize:                 expectedWorkerBatchSize,
					ExtendInterval:            expectedWorkerExtendInterval,
					DrainTimeout:              expectedWorkerDrainTimeout,
					ReceiveCountWarnThreshold: expectedWorkerReceiveCountWarnThreshold,
					CircuitFailureThreshold:   expectedWorkerCircuitFailureThreshold,
					CircuitOpenBackoffInitial: expectedWorkerCircuitOpenBackoffInitial,
					CircuitOpenBackoffMax:     expectedWorkerCircuitOpenBackoffMax,
					CircuitHalfOpenProbe:      expectedWorkerCircuitHalfOpenProbe,
					HealthListenAddr:          expectedWorkerHealthListenAddr,
					ProgressStaleAfter:        expectedWorkerProgressStaleAfter,
					NackBackoffInitial:        expectedWorkerNackBackoffInitial,
					NackBackoffMax:            expectedWorkerNackBackoffMax,
				},
				ConsumerQueue: ConsumerQueue{
					MaxMessages:       expectedConsumerQueueMaxMessagesInt32,
					WaitTimeSeconds:   expectedConsumerQueueWaitTimeSecondsInt32,
					VisibilityTimeout: expectedConsumerQueueVisibilityTimeoutInt32,
				},
				Outbox: Outbox{
					Publisher:    expectedOutboxPublisher,
					PollInterval: expectedOutboxPollInterval,
					ErrorBackoff: expectedOutboxErrorBackoff,
					BatchSize:    expectedOutboxBatchSize,
				},
				Auth: Auth{
					AllowedAlgorithms:      expectedAuthAllowedAlgorithms,
					ClockSkew:              expectedAuthClockSkew,
					JWKSCacheTTL:           expectedAuthJWKSCacheTTL,
					JWKSDiscoveryTTL:       expectedAuthDiscoveryTTL,
					JWKSUnknownKIDCooldown: expectedAuthUnknownKidCooldown,
				},
				ObjectStorage: ObjectStorage{
					Region:          expectedObjectStorageRegion,
					Bucket:          expectedObjectStorageBucket,
					AccessKeyID:     expectedObjectStorageAccessKeyID,
					SecretAccessKey: expectedObjectStorageSecretAccessKey,
					UsePathStyle:    expectedObjectStorageUsePathStyle,
					MaxUploadBytes:  expectedObjectStorageMaxUploadBytes,
				},
				Metrics: Metrics{
					Host:     expectedMetricsHost,
					Port:     expectedMetricsPort,
					UserName: expectedMetricsUserName,
					Password: expectedMetricsPassword,
				},
				Observability: Observability{
					TracesExporter:    expectedObservabilityTracesExporter,
					MetricsExporter:   expectedObservabilityMetricsExporter,
					LogsExporter:      expectedObservabilityLogsExporter,
					OTLPProtocol:      expectedObservabilityOTLPProtocol,
					MaskedDBQueryArgs: expectedObservabilityMaskedDBQueryArgs,
					TargetStatusCodes: expectedObservabilityTargetStatusCodes,
				},
				Realtime: Realtime{
					Region:            expectedRealtimeRegion,
					TableSuffix:       expectedRealtimeTableSuffix,
					Topic:             expectedRealtimeTopic,
					QueuePrefix:       expectedRealtimeQueuePrefix,
					DLQ:               expectedRealtimeDLQ,
					AccessKeyID:       expectedRealtimeAccessKeyID,
					SecretAccessKey:   expectedRealtimeSecretAccessKey,
					MaxConnections:    expectedRealtimeMaxConnections,
					ReplayConcurrency: expectedRealtimeReplayConcurrency,
				},
				Endpoint: Endpoint{
					OTLP:           expectedEndpointOTLP,
					JWKS:           expectedEndpointJWKS,
					ObjectStorage:  expectedEndpointObjectStorage,
					Realtime:       expectedEndpointRealtime,
					RealtimePubSub: expectedEndpointRealtimePubSub,
					Outbox:         expectedEndpointOutbox,
					OutboxQueue:    expectedEndpointOutboxQueue,
					ConsumerQueue:  expectedEndpointConsumerQueue,
					// sample-api:begin
					ExchangeRate: expectedEndpointExchangeRate,
					// sample-api:end
				},
				Database: Database{
					Host:                   expectedDBHost,
					Port:                   expectedDBPort,
					User:                   expectedDBUser,
					Password:               expectedDBPassword,
					Name:                   expectedDBName,
					SSLMode:                expectedDBSSLMode,
					PingTimeout:            expectedDBPingTimeout,
					SlowQueryWarnThreshold: expectedDBSlowQueryWarnThreshold,
					StatementTimeout:       expectedDBStatementTimeout,
					LockTimeout:            expectedDBLockTimeout,
					TxMaxRetries:           expectedDBTxMaxRetries,
					TxRetryBaseBackoff:     expectedDBTxRetryBaseBackoff,
					TxRetryMaxBackoff:      expectedDBTxRetryMaxBackoff,
				},
				DBConnection: DBConnection{
					MaxConns:    expectedDBMaxConnsInt32,
					MinConns:    expectedDBMinConnsInt32,
					MaxLifetime: expectedDBMaxLifetime,
					MaxIdleTime: expectedDBMaxIdleTime,
				},
				Security: Security{
					AllowedOrigins:            strings.Split(expectedAllowedOrigins, ","),
					CIDR:                      expectedCIDRStr,
					ContentTypeNosniff:        expectedContentTypeNosniff,
					XFrameOptions:             expectedXFrameOptions,
					HSTSMaxAge:                expectedHSTSMaxAge,
					HSTSExcludeSubdomains:     expectedHSTSExcludeSubdomains,
					HSTSPreloadEnabled:        expectedHSTSPreloadEnabled,
					ReferrerPolicy:            expectedReferrerPolicy,
					CrossOriginResourcePolicy: expectedCrossOriginResourcePolicy,
				},
				SecureCookie: SecureCookie{
					Secure:   expectedSecureCookieSecure,
					SameSite: expectedSecureCookieSameSite,
					Domain:   expectedSecureCookieDomain,
				},
			}

			actual := mockLoader(t)

			assert.Equal(t, expected, actual)
		})
	})
}

func Test_setEnvVarsForTesting(t *testing.T) { //nolint:paralleltest // t.Setenv/t.Chdir使用のため並列化不可
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv/t.Chdir使用のため並列化不可
		t.Run("setEnvVarsForTesting の環境変数設定は、テスト内で正しく反映される", func(t *testing.T) { //nolint:paralleltest // t.Setenv/t.Chdir使用のため並列化不可
			setEnvVarsForTesting(t)
			// OS
			assert.Equal(t, expectedOSTimeZone, os.Getenv("OS_TZ"))
			// Application
			assert.Equal(t, expectedApplicationEnv, os.Getenv("APP_ENV"))
			assert.Equal(t, expectedApplicationName, os.Getenv("APP_NAME"))
			assert.Equal(t, expectedApplicationMode, os.Getenv("APP_MODE"))
			assert.Equal(t, expectedApplicationLogLevel, os.Getenv("APP_LOG_LEVEL"))
			assert.Equal(t, expectedAppShutdownTimeoutStr, os.Getenv("APP_SHUTDOWN_TIMEOUT"))
			// Server
			assert.Equal(t, expectedServerHost, os.Getenv("SERVER_HOST"))
			assert.Equal(t, strconv.Itoa(expectedServerPort), os.Getenv("SERVER_PORT"))
			assert.Equal(t, expectedServerReadHeaderTimeoutStr, os.Getenv("SERVER_READ_HEADER_TIMEOUT"))
			assert.Equal(t, expectedServerReadTimeoutStr, os.Getenv("SERVER_READ_TIMEOUT"))
			assert.Equal(t, expectedServerWriteTimeoutStr, os.Getenv("SERVER_WRITE_TIMEOUT"))
			assert.Equal(t, expectedServerIdleTimeoutStr, os.Getenv("SERVER_IDLE_TIMEOUT"))
			// Metrics
			assert.Equal(t, expectedMetricsHost, os.Getenv("METRICS_HOST"))
			assert.Equal(t, strconv.Itoa(expectedMetricsPort), os.Getenv("METRICS_PORT"))
			assert.Equal(t, expectedMetricsUserName, os.Getenv("METRICS_USERNAME"))
			assert.Equal(t, expectedMetricsPassword, os.Getenv("METRICS_PASSWORD"))
			// Observability
			assert.Equal(t, expectedObservabilityTracesExporter, os.Getenv("OBS_TRACES_EXPORTER"))
			assert.Equal(t, expectedObservabilityMetricsExporter, os.Getenv("OBS_METRICS_EXPORTER"))
			assert.Equal(t, expectedObservabilityLogsExporter, os.Getenv("OBS_LOGS_EXPORTER"))
			assert.Equal(t, expectedEndpointOTLP, os.Getenv("ENDPOINT_OTLP"))
			assert.Equal(t, expectedObservabilityOTLPProtocol, os.Getenv("OBS_OTLP_PROTOCOL"))
			assert.Equal(t, strconv.FormatBool(expectedObservabilityMaskedDBQueryArgs), os.Getenv("OBS_MASKED_DB_QUERY_ARGS"))
			assert.Equal(t, expectedObservabilityTargetStatusCodesStr, os.Getenv("OBS_TARGET_STATUS_CODES"))
			// Database
			assert.Equal(t, expectedDBHost, os.Getenv("DB_HOST"))
			assert.Equal(t, strconv.Itoa(expectedDBPort), os.Getenv("DB_PORT"))
			assert.Equal(t, expectedDBUser, os.Getenv("DB_USER"))
			assert.Equal(t, expectedDBPassword, os.Getenv("DB_PASSWORD"))
			assert.Equal(t, expectedDBName, os.Getenv("DB_NAME"))
			assert.Equal(t, expectedDBSSLMode, os.Getenv("DB_SSL_MODE"))
			assert.Equal(t, expectedDBPingTimeoutStr, os.Getenv("DB_PING_TIMEOUT"))
			assert.Equal(t, expectedDBSlowQueryWarnThresholdStr, os.Getenv("DB_SLOW_QUERY_WARN_THRESHOLD"))
			// DBConnection
			assert.Equal(t, strconv.FormatInt(int64(expectedDBMaxConnsInt32), 10), os.Getenv("DBCONN_MAX_CONNS"))
			assert.Equal(t, strconv.FormatInt(int64(expectedDBMinConnsInt32), 10), os.Getenv("DBCONN_MIN_CONNS"))
			assert.Equal(t, expectedDBMaxLifetimeStr, os.Getenv("DBCONN_MAX_LIFETIME"))
			assert.Equal(t, expectedDBMaxIdleTimeStr, os.Getenv("DBCONN_MAX_IDLE_TIME"))
			// Security
			assert.Equal(t, expectedCIDRStr, os.Getenv("SECURITY_CIDR"))
			assert.Equal(t, expectedAllowedOrigins, os.Getenv("SECURITY_ALLOWED_ORIGINS"))
			assert.Equal(t, expectedContentTypeNosniff, os.Getenv("SECURITY_CONTENT_TYPE_NOSNIFF"))
			assert.Equal(t, expectedXFrameOptions, os.Getenv("SECURITY_X_FRAME_OPTIONS"))
			assert.Equal(t, expectedHSTSMaxAgeStr, os.Getenv("SECURITY_HSTS_MAX_AGE"))
			assert.Equal(t, strconv.FormatBool(expectedHSTSExcludeSubdomains), os.Getenv("SECURITY_HSTS_EXCLUDE_SUBDOMAINS"))
			assert.Equal(t, strconv.FormatBool(expectedHSTSPreloadEnabled), os.Getenv("SECURITY_HSTS_PRELOAD_ENABLED"))
			assert.Equal(t, expectedReferrerPolicy, os.Getenv("SECURITY_REFERRER_POLICY"))
			assert.Equal(t, expectedCrossOriginResourcePolicy, os.Getenv("SECURITY_CROSS_ORIGIN_RESOURCE_POLICY"))
			// Secure Cookie
			assert.Equal(t, strconv.FormatBool(*expectedSecureCookieSecure), os.Getenv("SECURE_COOKIE_SECURE"))
			assert.Equal(t, expectedSecureCookieSameSite, os.Getenv("SECURE_COOKIE_SAME_SITE"))
			assert.Equal(t, expectedSecureCookieDomain, os.Getenv("SECURE_COOKIE_DOMAIN"))
		})
	})
}
