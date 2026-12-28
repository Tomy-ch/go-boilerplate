package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"go-boilerplate/pkg/xerrors"
)

var errTestStopped = xerrors.New("テストが中断された")

type stoppedTB struct {
	testing.TB

	message string
}

func (*stoppedTB) Helper() {}

func (tb *stoppedTB) Errorf(format string, args ...any) { tb.message = fmt.Sprintf(format, args...) }

func (*stoppedTB) FailNow() { panic(errTestStopped) }

func TestMockConfigForTest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("MockConfigForTest は、テスト用の Config を返す", func(t *testing.T) {
			t.Parallel()
			//nolint:dupl // Config の全フィールドを網羅比較するための構造体リテラルであり、production 側期待値との重複は不可避
			expected := Config{
				os: OperatingSystemConfig{
					env: operatingSystemEnv{
						Timezone: expectedOSTimeZone,
					},
				},
				app: ApplicationConfig{
					env: applicationEnv{
						Env:             expectedApplicationEnv,
						Name:            expectedApplicationName,
						Mode:            expectedApplicationMode,
						LogLevel:        expectedApplicationLogLevel,
						ShutdownTimeout: expectedAppShutdownTimeout,
					},
				},
				server: ServerConfig{
					env: serverEnv{
						Host:              expectedServerHost,
						Port:              expectedServerPort,
						ReadHeaderTimeout: expectedServerReadHeaderTimeout,
						ReadTimeout:       expectedServerReadTimeout,
						WriteTimeout:      expectedServerWriteTimeout,
						IdleTimeout:       expectedServerIdleTimeout,
						BodyLimitMB:       expectedServerBodyLimitMB,
						RequestTimeout:    expectedServerRequestTimeout,
					},
				},
				metrics: MetricsConfig{
					env: metricsEnv{
						Host:     expectedMetricsHost,
						Port:     expectedMetricsPort,
						UserName: expectedMetricsUserName,
						Password: expectedMetricsPassword,
					},
				},
				observability: ObservabilityConfig{
					env: observabilityEnv{
						TracesExporter:    expectedObservabilityTracesExporter,
						MetricsExporter:   expectedObservabilityMetricsExporter,
						LogsExporter:      expectedObservabilityLogsExporter,
						OTLPProtocol:      expectedObservabilityOTLPProtocol,
						MaskedDBQueryArgs: expectedObservabilityMaskedDBQueryArgs,
					},
					targetStatusCodeSet: expectedObservabilityTargetStatusCodeSet,
				},
				database: DatabaseConfig{
					env: databaseEnv{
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
				},
				dbconnection: DBConnectionConfig{
					env: dbConnectionEnv{
						MaxConns:    expectedDBMaxConnsInt32,
						MinConns:    expectedDBMinConnsInt32,
						MaxLifetime: expectedDBMaxLifetime,
						MaxIdleTime: expectedDBMaxIdleTime,
					},
				},
				security: SecurityConfig{
					env: securityEnv{
						AllowedOrigins:            strings.Split(expectedAllowedOrigins, ","),
						ContentTypeNosniff:        expectedContentTypeNosniff,
						XFrameOptions:             expectedXFrameOptions,
						HSTSMaxAge:                expectedHSTSMaxAge,
						HSTSExcludeSubdomains:     expectedHSTSExcludeSubdomains,
						HSTSPreloadEnabled:        expectedHSTSPreloadEnabled,
						ReferrerPolicy:            expectedReferrerPolicy,
						CrossOriginResourcePolicy: expectedCrossOriginResourcePolicy,
					},
					cidr: expectedCIDR,
				},
				secureCookie: SecureCookieConfig{
					env: secureCookieEnv{
						Secure:   expectedSecureCookieSecure,
						SameSite: expectedSecureCookieSameSite,
						Domain:   expectedSecureCookieDomain,
					},
				},
				worker: WorkerConfig{
					env: workerEnv{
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
				},
				consumerQueue: ConsumerQueueConfig{
					env: consumerQueueEnv{
						Region:            expectedConsumerQueueRegion,
						URL:               expectedConsumerQueueURL,
						DLQURL:            expectedConsumerQueueDLQURL,
						AccessKeyID:       expectedConsumerQueueAccessKeyID,
						SecretAccessKey:   expectedConsumerQueueSecretAccessKey,
						MaxMessages:       expectedConsumerQueueMaxMessagesInt32,
						WaitTimeSeconds:   expectedConsumerQueueWaitTimeSecondsInt32,
						VisibilityTimeout: expectedConsumerQueueVisibilityTimeoutInt32,
					},
				},
				outbox: OutboxConfig{
					env: outboxEnv{
						Publisher:            expectedOutboxPublisher,
						PollInterval:         expectedOutboxPollInterval,
						ErrorBackoff:         expectedOutboxErrorBackoff,
						BatchSize:            expectedOutboxBatchSize,
						QueueRegion:          expectedOutboxQueueRegion,
						QueueURL:             expectedOutboxQueueURL,
						QueueAccessKeyID:     expectedOutboxQueueAccessKeyID,
						QueueSecretAccessKey: expectedOutboxQueueSecretAccessKey,
					},
				},
				auth: AuthConfig{
					env: authEnv{
						Issuer:                 expectedAuthIssuer,
						Audience:               expectedAuthAudience,
						AllowedAlgorithms:      expectedAuthAllowedAlgorithms,
						ClockSkew:              expectedAuthClockSkew,
						JWKSCacheTTL:           expectedAuthJWKSCacheTTL,
						JWKSDiscoveryTTL:       expectedAuthDiscoveryTTL,
						JWKSUnknownKIDCooldown: expectedAuthUnknownKidCooldown,
					},
				},
				objectStorage: ObjectStorageConfig{
					env: objectStorageEnv{
						Region:          expectedObjectStorageRegion,
						Bucket:          expectedObjectStorageBucket,
						AccessKeyID:     expectedObjectStorageAccessKeyID,
						SecretAccessKey: expectedObjectStorageSecretAccessKey,
						UsePathStyle:    expectedObjectStorageUsePathStyle,
						MaxUploadBytes:  expectedObjectStorageMaxUploadBytes,
					},
				},
				realtime: RealtimeConfig{
					env: realtimeEnv{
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
				},
				endpoint: EndpointConfig{
					env: endpointEnv{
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

		t.Run("開発専用サインインの入力は、本番の検証を通らない組み合わせでも設定へ届く", func(t *testing.T) {
			t.Parallel()

			cfg := MockConfigForTest(t, func(in *Loader) {
				in.LocalSignIn.Enabled = true
				in.LocalSignIn.MockIssuerPort = 2014
			})

			assert.True(t, NewLocalSignInConfig(cfg).Enabled())
			assert.Equal(t, "localhost:2014", NewLocalSignInConfig(cfg).IssuerHost())
		})

		t.Run("編集した CIDR を解析した結果が設定へ届く", func(t *testing.T) {
			t.Parallel()

			cfg := MockConfigForTest(t, func(in *Loader) { in.Security.CIDR = "10.1.0.0/16" })

			assert.Equal(t, "10.1.0.0/16", NewSecurityConfig(cfg).CIDR().String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("編集した CIDR が解析できなければ、その場でテストを失敗させる", func(t *testing.T) {
			t.Parallel()

			tb := &stoppedTB{TB: t}

			assert.PanicsWithValue(t, errTestStopped, func() {
				MockConfigForTest(tb, func(in *Loader) { in.Security.CIDR = "invalid_cidr" })
			})
			assert.Contains(t, tb.message, "SECURITY_CIDR")
		})
	})
}

func Test_mockLoader(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mockLoader は、テスト用の Loader を返す", func(t *testing.T) {
			t.Parallel()
			expected := Loader{
				OS: operatingSystemEnv{
					Timezone: expectedOSTimeZone,
				},
				App: applicationEnv{
					Env:             expectedApplicationEnv,
					Name:            expectedApplicationName,
					Mode:            expectedApplicationMode,
					LogLevel:        expectedApplicationLogLevel,
					ShutdownTimeout: expectedAppShutdownTimeout,
				},
				Server: serverEnv{
					Host:              expectedServerHost,
					Port:              expectedServerPort,
					ReadHeaderTimeout: expectedServerReadHeaderTimeout,
					ReadTimeout:       expectedServerReadTimeout,
					WriteTimeout:      expectedServerWriteTimeout,
					IdleTimeout:       expectedServerIdleTimeout,
					BodyLimitMB:       expectedServerBodyLimitMB,
					RequestTimeout:    expectedServerRequestTimeout,
				},
				Worker: workerEnv{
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
				ConsumerQueue: consumerQueueEnv{
					MaxMessages:       expectedConsumerQueueMaxMessagesInt32,
					WaitTimeSeconds:   expectedConsumerQueueWaitTimeSecondsInt32,
					VisibilityTimeout: expectedConsumerQueueVisibilityTimeoutInt32,
				},
				Outbox: outboxEnv{
					Publisher:    expectedOutboxPublisher,
					PollInterval: expectedOutboxPollInterval,
					ErrorBackoff: expectedOutboxErrorBackoff,
					BatchSize:    expectedOutboxBatchSize,
				},
				Auth: authEnv{
					AllowedAlgorithms:      expectedAuthAllowedAlgorithms,
					ClockSkew:              expectedAuthClockSkew,
					JWKSCacheTTL:           expectedAuthJWKSCacheTTL,
					JWKSDiscoveryTTL:       expectedAuthDiscoveryTTL,
					JWKSUnknownKIDCooldown: expectedAuthUnknownKidCooldown,
				},
				ObjectStorage: objectStorageEnv{
					Region:          expectedObjectStorageRegion,
					Bucket:          expectedObjectStorageBucket,
					AccessKeyID:     expectedObjectStorageAccessKeyID,
					SecretAccessKey: expectedObjectStorageSecretAccessKey,
					UsePathStyle:    expectedObjectStorageUsePathStyle,
					MaxUploadBytes:  expectedObjectStorageMaxUploadBytes,
				},
				Metrics: metricsEnv{
					Host:     expectedMetricsHost,
					Port:     expectedMetricsPort,
					UserName: expectedMetricsUserName,
					Password: expectedMetricsPassword,
				},
				Observability: observabilityEnv{
					TracesExporter:    expectedObservabilityTracesExporter,
					MetricsExporter:   expectedObservabilityMetricsExporter,
					LogsExporter:      expectedObservabilityLogsExporter,
					OTLPProtocol:      expectedObservabilityOTLPProtocol,
					MaskedDBQueryArgs: expectedObservabilityMaskedDBQueryArgs,
					TargetStatusCodes: expectedObservabilityTargetStatusCodes,
				},
				Realtime: realtimeEnv{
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
				Endpoint: endpointEnv{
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
				Database: databaseEnv{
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
				DBConnection: dbConnectionEnv{
					MaxConns:    expectedDBMaxConnsInt32,
					MinConns:    expectedDBMinConnsInt32,
					MaxLifetime: expectedDBMaxLifetime,
					MaxIdleTime: expectedDBMaxIdleTime,
				},
				Security: securityEnv{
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
				SecureCookie: secureCookieEnv{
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
