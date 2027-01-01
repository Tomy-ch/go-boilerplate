package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setLocalSignInEnvForTesting(t *testing.T) {
	t.Helper()

	saved := embeddedAppEnv
	t.Cleanup(func() { embeddedAppEnv = saved })

	setEnvVarsForTesting(t)
	in := localSignInLoader()
	t.Setenv("APP_ENV", in.App.Env)
	t.Setenv("APP_MODE", in.App.Mode)
	t.Setenv(authIssuerEnvKey, in.Auth.Issuer)
	t.Setenv("AUTH_AUDIENCE", in.Auth.Audience)
	t.Setenv("AUTH_ALLOWED_ALGORITHMS", strings.Join(in.Auth.AllowedAlgorithms, ","))
	t.Setenv("ENDPOINT_JWKS", in.Endpoint.JWKS)
	t.Setenv("LOCAL_SIGN_IN_ENABLED", strconv.FormatBool(in.LocalSignIn.Enabled))
	t.Setenv("LOCAL_SIGN_IN_CONTAINER_LISTEN", strconv.FormatBool(in.LocalSignIn.ContainerListen))
	t.Setenv("LOCAL_SIGN_IN_TLS_CERT", in.LocalSignIn.TLSCertificate)
	t.Setenv("LOCAL_SIGN_IN_TLS_KEY", in.LocalSignIn.TLSKey)
	t.Setenv("LOCAL_SIGN_IN_BFF_PUBLIC_KEY", in.LocalSignIn.BFFPublicKey)
	t.Setenv("LOCAL_SIGN_IN_MOCK_ISSUER_PORT", strconv.Itoa(int(in.LocalSignIn.MockIssuerPort)))
	t.Setenv("LOCAL_SIGN_IN_FIXTURE_INPUT", in.LocalSignIn.FixtureInput)
}

func TestNew(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("環境変数から実行計画の有効化と期限を読み込む", func(t *testing.T) {
			setEnvVarsForTesting(t)
			until := time.Now().Add(time.Minute).Format(time.RFC3339)
			t.Setenv("DB_EXPLAIN_ENABLED", "true")
			t.Setenv("DB_EXPLAIN_UNTIL", until)

			cfg, err := New()
			require.NoError(t, err)
			db := NewDatabaseConfig(cfg)
			assert.True(t, db.ExplainEnabled())
			assert.Equal(t, until, db.ExplainUntil())
		})

		t.Run("configに必要な環境変数が全て設定されている場合", func(t *testing.T) { //nolint:paralleltest // t.Setenv/t.Chdir使用のため並列化不可
			setEnvVarsForTesting(t)
			//nolint:dupl // Config の全フィールドを網羅比較するための構造体リテラルであり、mock 側期待値との重複は不可避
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

			actual, err := New()

			require.NoError(t, err)
			assert.Equal(t, expected, actual)
		})

		t.Run("DB_DRIVERの有無と値によらずDB設定が変わらないこと", func(t *testing.T) {
			setEnvVarsForTesting(t)
			restoreEnvAfterTest(t)
			require.NoError(t, os.Unsetenv("DB_DRIVER"))

			unset, err := New()
			require.NoError(t, err)

			t.Run("DB_DRIVERがpgxの場合", func(t *testing.T) {
				t.Setenv("DB_DRIVER", "pgx")

				actual, err := New()

				require.NoError(t, err)
				assert.Equal(t, unset.database, actual.database)
			})

			t.Run("DB_DRIVERが未対応のmysqlの場合", func(t *testing.T) {
				t.Setenv("DB_DRIVER", "mysql")

				actual, err := New()

				require.NoError(t, err)
				assert.Equal(t, unset.database, actual.database)
			})

			t.Run("DB_DRIVERが空文字の場合", func(t *testing.T) {
				t.Setenv("DB_DRIVER", "")

				actual, err := New()

				require.NoError(t, err)
				assert.Equal(t, unset.database, actual.database)
			})

			t.Run("DB_DRIVERが大文字のPGXの場合", func(t *testing.T) {
				t.Setenv("DB_DRIVER", "PGX")

				actual, err := New()

				require.NoError(t, err)
				assert.Equal(t, unset.database, actual.database)
			})

			t.Run("DB_DRIVERが前後に空白を含むpgxの場合", func(t *testing.T) {
				t.Setenv("DB_DRIVER", " pgx ")

				actual, err := New()

				require.NoError(t, err)
				assert.Equal(t, unset.database, actual.database)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("埋め込み環境がlocalでなければ、実行時の設定がlocalでも開発専用サインインを拒否する", func(t *testing.T) { //nolint:paralleltest // t.Setenv とパッケージ変数を使うため並列化不可
			setLocalSignInEnvForTesting(t)

			embeddedAppEnv = EnvLocal
			accepted, err := New()
			require.NoError(t, err)
			assert.True(t, NewLocalSignInConfig(accepted).Enabled())

			embeddedAppEnv = EnvDevelopment
			rejected, err := New()
			assert.Zero(t, rejected)
			require.ErrorIs(t, err, ErrFailedToParseConfig)
		})

		t.Run("開発専用サインインの違反は、全体の検証より後、CIDRの解析より先に返す", func(t *testing.T) {
			setLocalSignInEnvForTesting(t)
			embeddedAppEnv = EnvDevelopment
			t.Setenv("SECURITY_CIDR", "invalid_cidr")

			_, err := New()
			require.ErrorIs(t, err, ErrFailedToParseConfig)
			require.NotErrorIs(t, err, ErrFailedToParseCIDR)

			t.Setenv("APP_LOG_LEVEL", "invalid_level")

			_, err = New()
			require.ErrorIs(t, err, ErrInvalidLogLevel)
		})

		t.Run("configに必要な環境変数が不足している場合", func(t *testing.T) {
			t.Setenv("SERVER_ENV", expectedApplicationEnv)

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorContains(t, err, "APP_MODE")
		})

		t.Run("型へ変換できない値がある場合、環境変数の名前を返し、値は返さない", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("DB_STATEMENT_TIMEOUT", "rejected-input")

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorIs(t, err, ErrFailedToParseConfig)
			require.ErrorContains(t, err, `environment variable "DB_STATEMENT_TIMEOUT" is not a valid time.Duration`)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "rejected-input")
		})

		t.Run("型の違い、未設定、空が同時にある場合、全部の環境変数の名前を返し、値は返さない", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("SERVER_PORT", "rejected-input")
			t.Setenv("DB_PORT", "rejected-input")
			t.Setenv("OS_TZ", "")
			require.NoError(t, os.Unsetenv("APP_MODE"))

			_, err := New()
			require.ErrorIs(t, err, ErrFailedToParseConfig)
			require.ErrorContains(t, err, `environment variable "SERVER_PORT" is not a valid int`)
			require.ErrorContains(t, err, `environment variable "DB_PORT" is not a valid int`)
			require.ErrorContains(t, err, `environment variable "OS_TZ" should not be empty`)
			require.ErrorContains(t, err, `required environment variable "APP_MODE" is not set`)
			require.NotErrorIs(t, err, errUnreadableEnv)
			assert.NotContains(t, err.Error(), "rejected-input")
			assert.NotContains(t, fmt.Sprintf("%+v", err), "rejected-input")
		})

		t.Run("バリデート結果がエラーの場合", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("APP_MODE", "invalid_env")

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorIs(t, err, ErrInvalidAppMode)
		})

		t.Run("CIDRのパースに失敗した場合", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("SECURITY_CIDR", "invalid_cidr") // 無効なCIDR

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorIs(t, err, ErrFailedToParseCIDR)
			require.ErrorContains(t, err, "SECURITY_CIDR")
		})

		t.Run("OS_TZが空文字の場合、notEmptyでエラーになること", func(t *testing.T) {
			// 空文字は required を通過するうえ、time.LoadLocation("") が UTC を返して
			// 設定ミスが無警告で通るため、notEmpty で起動時に落とす。
			setEnvVarsForTesting(t)
			t.Setenv("OS_TZ", "")

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorContains(t, err, "OS_TZ")
		})

		t.Run("METRICS_USERNAMEが空文字の場合、notEmptyでエラーになること", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("METRICS_USERNAME", "") // 空文字は required を通過するが notEmpty で弾く

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorContains(t, err, "METRICS_USERNAME")
		})

		t.Run("METRICS_PASSWORDが空文字の場合、notEmptyでエラーになること", func(t *testing.T) {
			setEnvVarsForTesting(t)
			t.Setenv("METRICS_PASSWORD", "") // 空文字は required を通過するが notEmpty で弾く

			actual, err := New()
			assert.Zero(t, actual)
			require.ErrorContains(t, err, "METRICS_PASSWORD")
		})
	})
}

func Test_validateConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		cfg := mockLoader(t)

		err := validateConfig(cfg)
		require.NoError(t, err)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本番環境で実行計画の終了時刻がなければ拒否する", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Env = EnvProduction
			cfg.Database.ExplainEnabled = true

			err := validateConfig(cfg)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_EXPLAIN_UNTIL")
		})

		t.Run("アプリケーション設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Mode = "invalid_mode" // 無効なアプリケーションモード

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrInvalidAppMode)
		})

		t.Run("サーバー設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.ReadHeaderTimeout = 0 // 無効なReadHeaderTimeout

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrInvalidReadHeaderTimeout)
		})

		t.Run("DB設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Database.SlowQueryWarnThreshold = -1 // 無効なスロークエリ警告閾値

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrInvalidSlowQueryWarnThreshold)
		})

		t.Run("DBコネクション設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.DBConnection.MinConns = cfg.DBConnection.MaxConns + 1 // MinConnsがMaxConnsを超える

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrInvalidExceedMaxConns)
		})

		t.Run("セキュリティ設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Security.AllowedOrigins = []string{} // 空のAllowedOrigins

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrEmptyAllowedOrigins)
		})

		t.Run("メトリクス設定でエラーが発生する場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Metrics.Port = MinPort - 1 // 無効なポート番号

			err := validateConfig(cfg)
			require.ErrorIs(t, err, ErrInvalidMetricsPortRange)
		})
	})
}

func Test_validateExplainConfig(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 2, 0, 0, 0, 0, time.UTC)
	future := now.Add(time.Minute).Format(time.RFC3339)
	const maxThreshold = 2147483647 * time.Millisecond

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無効なら期限がなくても起動できる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateExplainConfig(EnvProduction, databaseEnv{}, now))
		})

		t.Run("ステージングは期限なしで有効にできる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateExplainConfig(EnvStaging, databaseEnv{ExplainEnabled: true}, now))
		})

		t.Run("期限がちょうど1時間先で閾値が1msなら受理する", func(t *testing.T) {
			t.Parallel()
			require.NoError(
				t,
				validateExplainConfig(
					EnvProduction,
					databaseEnv{
						ExplainEnabled:         true,
						ExplainUntil:           now.Add(time.Hour).Format(time.RFC3339),
						SlowQueryWarnThreshold: time.Millisecond,
					},
					now,
				),
			)
		})

		t.Run("閾値がPostgreSQLの上限なら受理する", func(t *testing.T) {
			t.Parallel()
			require.NoError(
				t,
				validateExplainConfig(
					EnvProduction,
					databaseEnv{ExplainEnabled: true, ExplainUntil: future, SlowQueryWarnThreshold: maxThreshold},
					now,
				),
			)
		})

		t.Run("期限と現在時刻が同じなら通常の閾値で起動できる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateExplainConfig(EnvProduction, databaseEnv{ExplainEnabled: true, ExplainUntil: now.Format(time.RFC3339)}, now))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象外の環境で有効にすると拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(EnvDast, databaseEnv{ExplainEnabled: true}, now)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_EXPLAIN_ENABLED")
		})

		t.Run("期限がRFC 3339形式でなければ拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(EnvProduction, databaseEnv{ExplainEnabled: true, ExplainUntil: "tomorrow"}, now)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_EXPLAIN_UNTIL")
		})

		t.Run("期限が1時間を1秒でも超えると拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(
				EnvProduction,
				databaseEnv{
					ExplainEnabled:         true,
					ExplainUntil:           now.Add(time.Hour + time.Second).Format(time.RFC3339),
					SlowQueryWarnThreshold: time.Millisecond,
				},
				now,
			)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_EXPLAIN_UNTIL")
		})

		t.Run("診断中の閾値が0なら拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(EnvProduction, databaseEnv{ExplainEnabled: true, ExplainUntil: future}, now)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_SLOW_QUERY_WARN_THRESHOLD")
		})

		t.Run("閾値にミリ秒未満の端数があれば拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(
				EnvProduction,
				databaseEnv{ExplainEnabled: true, ExplainUntil: future, SlowQueryWarnThreshold: 1500 * time.Microsecond},
				now,
			)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_SLOW_QUERY_WARN_THRESHOLD")
		})

		t.Run("閾値がPostgreSQLの上限を1ms超えると拒否する", func(t *testing.T) {
			t.Parallel()
			err := validateExplainConfig(
				EnvProduction,
				databaseEnv{ExplainEnabled: true, ExplainUntil: future, SlowQueryWarnThreshold: maxThreshold + time.Millisecond},
				now,
			)
			require.ErrorIs(t, err, errInvalidConfig)
			require.ErrorContains(t, err, "DB_SLOW_QUERY_WARN_THRESHOLD")
		})
	})
}

//nolint:paralleltest // embeddedAppEnv パッケージ変数を操作するため並列化不可
func Test_validateEmbeddedEnv(t *testing.T) {
	restore := func() func() {
		saved := embeddedAppEnv
		return func() { embeddedAppEnv = saved }
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("productionモードで本番素性(prd)の埋め込みenvの場合、エラーが返されないこと", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvProduction

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.NoError(t, validateConfig(cfg))
		})

		t.Run("productionモードで未知の環境素性の場合はdeny-listにないため許容されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = "unknown-future-env"

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.NoError(t, validateConfig(cfg))
		})

		t.Run("developmentモードでは非本番素性の埋め込みenvでも許容されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvLocal

			cfg := mockLoader(t)
			cfg.App.Mode = DevelopmentMode

			require.NoError(t, validateConfig(cfg))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("productionモードでlocal素性の埋め込みenvの場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvLocal

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})

		t.Run("productionモードでci素性の埋め込みenvの場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvCI

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})

		t.Run("productionモードでtest素性の埋め込みenvの場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvTest

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})

		t.Run("productionモードでdast素性の埋め込みenvの場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvDast

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})

		t.Run("productionモードでdevelopment素性の埋め込みenvの場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = EnvDevelopment

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})

		t.Run("productionモードで埋め込みenvが空の場合、エラーが返されること", func(t *testing.T) {
			defer restore()()
			embeddedAppEnv = ""

			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode

			require.ErrorIs(t, validateConfig(cfg), ErrEmbeddedEnvMismatch)
		})
	})
}

func Test_validateApplicationConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		cfg := mockLoader(t)
		err := validateApplicationConfig(cfg.App)
		require.NoError(t, err)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("無効なアプリケーションモード", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Mode = "invalid_mode" // 無効なアプリケーションモード

			err := validateApplicationConfig(cfg.App)
			require.ErrorIs(t, err, ErrInvalidAppMode)
		})

		t.Run("無効なログレベル", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.LogLevel = "invalid_level"

			err := validateApplicationConfig(cfg.App)
			require.ErrorIs(t, err, ErrInvalidLogLevel)
		})
	})
}

func Test_validateServerConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		cfg := mockLoader(t)
		err := validateServerConfig(cfg.Server)
		require.NoError(t, err)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("無効なポート番号", func(t *testing.T) {
			t.Parallel()

			t.Run("ポート番号がMinPort未満の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Server.Port = MinPort - 1 // 無効なポート番号（下限境界）

				err := validateServerConfig(cfg.Server)
				require.ErrorIs(t, err, ErrInvalidPortRange)
			})

			t.Run("ポート番号がMaxPortを超えている場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Server.Port = MaxPort + 1 // 無効なポート番号（上限境界）

				err := validateServerConfig(cfg.Server)
				require.ErrorIs(t, err, ErrInvalidPortRange)
			})
		})

		t.Run("ReadHeaderTimeoutが無効な場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.ReadHeaderTimeout = 0 // 無効なReadHeaderTimeout

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrInvalidReadHeaderTimeout)
		})

		t.Run("ReadTimeoutが無効な場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.ReadTimeout = 0 // 無効なReadTimeout

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrInvalidReadTimeout)
		})

		t.Run("WriteTimeoutが無効な場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.WriteTimeout = 0 // 無効なWriteTimeout

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrInvalidWriteTimeout)
		})

		t.Run("IdleTimeoutが無効な場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.IdleTimeout = 0 // 無効なIdleTimeout

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrInvalidIdleTimeout)
		})

		t.Run("ReadHeaderTimeoutがReadTimeoutを超えている場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.ReadHeaderTimeout = cfg.Server.ReadTimeout + cfg.Server.ReadTimeout

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrReadHeaderTimeoutExceedsReadTimeout)
		})

		t.Run("WriteTimeoutがRequestTimeout未満の場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.WriteTimeout = cfg.Server.RequestTimeout - time.Second // RequestTimeout より 1s 短い

			err := validateServerConfig(cfg.Server)
			require.ErrorIs(t, err, ErrWriteTimeoutBelowRequestTimeout)
		})

		t.Run("WriteTimeoutがRequestTimeoutと同値の場合は許容されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Server.WriteTimeout = cfg.Server.RequestTimeout // 境界値: 等値は有効

			err := validateServerConfig(cfg.Server)
			require.NoError(t, err)
		})
	})
}

func Test_validateMetricsConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("デフォルトのポート番号は許容されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			err := validateMetricsConfig(cfg.Metrics)
			require.NoError(t, err)
		})

		t.Run("ポート番号がMinPortの場合は許容されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Metrics.Port = MinPort // 有効範囲の下限境界
			err := validateMetricsConfig(cfg.Metrics)
			require.NoError(t, err)
		})

		t.Run("ポート番号がMaxPortの場合は許容されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Metrics.Port = MaxPort // 有効範囲の上限境界
			err := validateMetricsConfig(cfg.Metrics)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポート番号がMinPort未満の場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Metrics.Port = MinPort - 1 // 無効なポート番号（下限境界）
			err := validateMetricsConfig(cfg.Metrics)
			require.ErrorIs(t, err, ErrInvalidMetricsPortRange)
		})

		t.Run("ポート番号がMaxPortを超えている場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Metrics.Port = MaxPort + 1 // 無効なポート番号（上限境界）
			err := validateMetricsConfig(cfg.Metrics)
			require.ErrorIs(t, err, ErrInvalidMetricsPortRange)
		})
	})
}

func Test_validateServerShutdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("shutdownがrequestを上回る場合は成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateServerShutdown(90*time.Second, 60*time.Second))
		})

		t.Run("shutdownがrequestと同値の場合は許容される", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateServerShutdown(60*time.Second, 60*time.Second)) // 境界値: 等値は有効
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("shutdownがrequest未満の場合はErrShutdownTimeoutBelowRequestTimeoutを返す", func(t *testing.T) {
			t.Parallel()
			err := validateServerShutdown(60*time.Second-time.Second, 60*time.Second)
			require.ErrorIs(t, err, ErrShutdownTimeoutBelowRequestTimeout)
		})
	})
}

func Test_validateUploadBodyLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ボディ上限がアップロード上限を上回る場合は成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateUploadBodyLimit(6, 5_242_880))
		})

		t.Run("ボディ上限がアップロード上限を1バイト上回る場合は成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateUploadBodyLimit(1, BytesPerMB-1)) // 境界値: 上回れば可
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ボディ上限がアップロード上限と同値の場合はErrBodyLimitBelowMaxUploadBytesを返す", func(t *testing.T) {
			t.Parallel()
			err := validateUploadBodyLimit(1, BytesPerMB) // 境界値: 等値はマルチパート分の余裕が無く不可
			require.ErrorIs(t, err, ErrBodyLimitBelowMaxUploadBytes)
		})

		t.Run("ボディ上限がアップロード上限を下回る場合はErrBodyLimitBelowMaxUploadBytesを返す", func(t *testing.T) {
			t.Parallel()
			err := validateUploadBodyLimit(5, 5_242_880)
			require.ErrorIs(t, err, ErrBodyLimitBelowMaxUploadBytes)
		})
	})
}

func Test_validateDatabaseConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定の設定は通る", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			err := validateDatabaseConfig(cfg.Database)
			require.NoError(t, err)
		})

		t.Run("データベース名", func(t *testing.T) {
			t.Parallel()

			t.Run("local は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "local"

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})

			t.Run("wt4_test は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "wt4_test"

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})

			t.Run("my-app.db は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "my-app.db"

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})
		})

		t.Run("文の実行時間の上限", func(t *testing.T) {
			t.Parallel()

			t.Run("0 は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.StatementTimeout = 0

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})

			t.Run("1ms は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.StatementTimeout = time.Millisecond

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})
		})

		t.Run("データベースのパスワードが空でも通る", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Database.Password = ""

			err := validateDatabaseConfig(cfg.Database)
			require.NoError(t, err)
		})

		t.Run("ロック待ちの上限", func(t *testing.T) {
			t.Parallel()

			t.Run("0 は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.LockTimeout = 0

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})

			t.Run("1ms は通る", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.LockTimeout = time.Millisecond

				err := validateDatabaseConfig(cfg.Database)
				require.NoError(t, err)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("無効なデータベースポート番号", func(t *testing.T) {
			t.Parallel()

			t.Run("ポート番号がMinPort未満の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Port = MinPort - 1 // 無効なデータベースポート番号

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBPortRange)
			})

			t.Run("ポート番号がMaxPortを超えている場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Port = MaxPort + 1 // 無効なデータベースポート番号

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBPortRange)
			})
		})

		t.Run("無効なデータベースPingタイムアウト", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Database.PingTimeout = 0 // 無効なデータベースPingタイムアウト

			err := validateDatabaseConfig(cfg.Database)
			require.ErrorIs(t, err, ErrInvalidDBPingTimeout)
		})

		t.Run("無効なスロークエリ警告閾値", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Database.SlowQueryWarnThreshold = -1 // 無効なスロークエリ警告閾値

			err := validateDatabaseConfig(cfg.Database)
			require.ErrorIs(t, err, ErrInvalidSlowQueryWarnThreshold)
		})

		t.Run("無効なデータベースのホスト", func(t *testing.T) {
			t.Parallel()

			t.Run("空の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Host = ""

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBHost)
			})

			t.Run("ポートを含む場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Host = "db.invalid:5432"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBHost)
			})

			t.Run("エラーの文に設定の値を含まない", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Host = "db.invalid:5432"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBHost)
				assert.NotContains(t, err.Error(), "db.invalid")
				assert.NotContains(t, err.Error(), "5432")
			})
		})

		t.Run("データベースのユーザー名が空の場合、エラーを返す", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Database.User = ""

			err := validateDatabaseConfig(cfg.Database)
			require.ErrorIs(t, err, ErrInvalidDBUser)
		})

		t.Run("無効なデータベース名", func(t *testing.T) {
			t.Parallel()

			t.Run("空の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = ""

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBName)
			})

			t.Run("接続 URL の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "postgres://db.invalid/app"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBName)
			})

			t.Run("ユーザー名とホストを含む場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "app@db.invalid"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBName)
			})

			t.Run("キーと値の形の接続文字列の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "host=db.invalid"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBName)
			})

			t.Run("エラーの文に設定の値を含まない", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.Name = "host=db.invalid"

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBName)
				assert.NotContains(t, err.Error(), "db.invalid")
			})
		})

		t.Run("無効な文の実行時間の上限", func(t *testing.T) {
			t.Parallel()

			t.Run("負の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.StatementTimeout = -time.Millisecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBStatementTimeout)
			})

			t.Run("1ms 未満の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.StatementTimeout = 500 * time.Microsecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBStatementTimeout)
			})

			t.Run("1ms 未満の端数がある場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.StatementTimeout = 1500 * time.Microsecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBStatementTimeout)
			})
		})

		t.Run("無効なロック待ちの上限", func(t *testing.T) {
			t.Parallel()

			t.Run("負の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.LockTimeout = -time.Millisecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBLockTimeout)
			})

			t.Run("1ms 未満の場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.LockTimeout = 500 * time.Microsecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBLockTimeout)
			})

			t.Run("1ms 未満の端数がある場合", func(t *testing.T) {
				t.Parallel()
				cfg := mockLoader(t)
				cfg.Database.LockTimeout = 1500 * time.Microsecond

				err := validateDatabaseConfig(cfg.Database)
				require.ErrorIs(t, err, ErrInvalidDBLockTimeout)
			})
		})
	})
}

func Test_validateDBConnectionConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		cfg := mockLoader(t)
		err := validateDBConnectionConfig(cfg.DBConnection)
		require.NoError(t, err)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("MinConnsがMaxConnsを超えている場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.DBConnection.MinConns = cfg.DBConnection.MaxConns + 1 // MinConnsがMaxConnsを超える

			err := validateDBConnectionConfig(cfg.DBConnection)
			require.ErrorIs(t, err, ErrInvalidExceedMaxConns)
		})
	})
}

func Test_validateSecurityConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定の許可オリジンの場合、エラーが返されないこと", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.NoError(t, err)
		})

		t.Run("127.0.0.1へのHTTPは許可されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Security.AllowedOrigins = []string{"http://127.0.0.1"} // localhost 同等のループバック

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.NoError(t, err)
		})

		t.Run("localhost以外でもHTTPSは許可されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Security.AllowedOrigins = []string{"https://example.com"} // 非ループバックでも HTTPS なら許可

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.NoError(t, err)
		})

		t.Run("developmentモードならワイルドカードが許可されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Mode = DevelopmentMode
			cfg.Security.AllowedOrigins = []string{WildcardOrigin}

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("AllowedOriginsが空の場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Security.AllowedOrigins = []string{} // 空のAllowedOrigins

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.ErrorIs(t, err, ErrEmptyAllowedOrigins)
		})

		t.Run("localhost以外でHTTPが許可されている場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.Security.AllowedOrigins = []string{"http://example.com"} // localhost以外のHTTP

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.ErrorIs(t, err, ErrHTTPOnlyAllowedForLocalhost)
		})

		t.Run("productionモードでワイルドカードが指定された場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode
			cfg.Security.AllowedOrigins = []string{WildcardOrigin}

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.ErrorIs(t, err, ErrWildcardOriginNotProduction)
		})

		t.Run("productionモードで具体オリジンに混じったワイルドカードも拒否されること", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			cfg.App.Mode = ProductionMode
			cfg.Security.AllowedOrigins = []string{"https://example.com", WildcardOrigin}

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.ErrorIs(t, err, ErrWildcardOriginNotProduction)
		})

		t.Run("オリジンのURLパースに失敗した場合", func(t *testing.T) {
			t.Parallel()
			cfg := mockLoader(t)
			// 制御文字を含む URL は url.Parse がエラーを返す。
			cfg.Security.AllowedOrigins = []string{"http://example.com/\x7f"}

			err := validateSecurityConfig(cfg.Security, cfg.App)
			require.ErrorIs(t, err, ErrHTTPOnlyAllowedForLocalhost)
		})
	})
}

func Test_buildConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み立てた後に入力を書き換えても、設定は変わらない", func(t *testing.T) {
			t.Parallel()
			in := Loader{
				Observability: observabilityEnv{TargetStatusCodes: []int{500}},
				Security:      securityEnv{AllowedOrigins: []string{"https://example.com"}},
				SecureCookie:  secureCookieEnv{Secure: new(true)},
				Auth:          authEnv{AllowedAlgorithms: []string{"RS256"}},
			}

			cidr := &net.IPNet{IP: net.IP{10, 1, 0, 0}, Mask: net.CIDRMask(16, 32)}

			cfg := buildConfig(in, cidr)
			cidr.IP[0] = 192
			cidr.Mask[1] = 0
			in.Observability.TargetStatusCodes[0] = 404
			in.Security.AllowedOrigins[0] = "https://changed.example"
			*in.SecureCookie.Secure = false
			in.Auth.AllowedAlgorithms[0] = "none"

			assert.True(t, NewObservabilityConfig(cfg).IsTargetStatusCode(500))
			assert.False(t, NewObservabilityConfig(cfg).IsTargetStatusCode(404))
			assert.Equal(t, []string{"https://example.com"}, NewSecurityConfig(cfg).AllowedOrigins())
			assert.Equal(t, new(true), NewSecureCookieConfig(cfg).Secure())
			assert.Equal(t, []string{"RS256"}, NewAuthConfig(cfg).AllowedAlgorithms())
			assert.Equal(t, "10.1.0.0/16", NewSecurityConfig(cfg).CIDR().String())
		})

		t.Run("Secure 属性の未指定と false の指定を区別して保つ", func(t *testing.T) {
			t.Parallel()
			unset := buildConfig(Loader{}, nil)
			disabled := buildConfig(Loader{SecureCookie: secureCookieEnv{Secure: new(false)}}, nil)

			assert.Nil(t, NewSecureCookieConfig(unset).Secure())
			assert.Equal(t, new(false), NewSecureCookieConfig(disabled).Secure())
		})
	})
}

func Test_cloneIPNet(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ範囲を返し、複製を書き換えても元は変わらない", func(t *testing.T) {
			t.Parallel()
			original := &net.IPNet{IP: net.IP{10, 1, 0, 0}, Mask: net.CIDRMask(16, 32)}

			cloned := cloneIPNet(original)
			assert.Equal(t, original, cloned)
			cloned.IP[0] = 192
			cloned.Mask[1] = 0

			assert.Equal(t, "10.1.0.0/16", original.String())
		})

		t.Run("nil なら nil を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, cloneIPNet(nil))
		})
	})
}

func Test_buildStatusCodeSet(t *testing.T) {
	t.Parallel()

	codes := []int{200, 400, 500}
	expected := map[int]bool{
		200: true,
		400: true,
		500: true,
	}

	actual := buildStatusCodeSet(codes)
	assert.Equal(t, expected, actual)
}

func Test_parseCIDR(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な CIDR の場合、解析済みの *net.IPNet を返す", func(t *testing.T) {
			t.Parallel()

			actual, err := parseCIDR("192.168.0.0/16")
			require.NoError(t, err)
			require.NotNil(t, actual)
			assert.Equal(t, "192.168.0.0/16", actual.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正な CIDR の場合、ErrFailedToParseCIDR を返す", func(t *testing.T) {
			t.Parallel()

			actual, err := parseCIDR("invalid_cidr")
			assert.Nil(t, actual)
			require.ErrorIs(t, err, ErrFailedToParseCIDR)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "invalid_cidr")
		})
	})
}

func Test_validatePortRange(t *testing.T) {
	t.Parallel()

	sentinel := ErrInvalidPortRange

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最小ポートの場合、nil を返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validatePortRange(MinPort, sentinel))
		})

		t.Run("最大ポートの場合、nil を返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, validatePortRange(MaxPort, sentinel))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最小ポート未満の場合、渡したエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, validatePortRange(MinPort-1, sentinel), sentinel)
		})

		t.Run("最大ポート超過の場合、渡したエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, validatePortRange(MaxPort+1, sentinel), sentinel)
		})
	})
}

func TestValidateServerShutdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シャットダウン猶予がリクエスト予算を上回る場合、nilを返す", func(t *testing.T) {
			t.Parallel()

			appCfg := ApplicationConfig{env: applicationEnv{ShutdownTimeout: 90 * time.Second}}
			srvCfg := ServerConfig{env: serverEnv{RequestTimeout: 60 * time.Second}}

			require.NoError(t, ValidateServerShutdown(appCfg, srvCfg))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シャットダウン猶予がリクエスト予算を下回る場合、ErrShutdownTimeoutBelowRequestTimeoutを返す", func(t *testing.T) {
			t.Parallel()

			appCfg := ApplicationConfig{env: applicationEnv{ShutdownTimeout: 60*time.Second - time.Second}}
			srvCfg := ServerConfig{env: serverEnv{RequestTimeout: 60 * time.Second}}

			err := ValidateServerShutdown(appCfg, srvCfg)
			require.ErrorIs(t, err, ErrShutdownTimeoutBelowRequestTimeout)
		})
	})
}

func TestValidateUploadBodyLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ボディ上限がアップロード上限を上回る場合、nilを返す", func(t *testing.T) {
			t.Parallel()

			srvCfg := ServerConfig{env: serverEnv{BodyLimitMB: 6}}
			objCfg := ObjectStorageConfig{env: objectStorageEnv{MaxUploadBytes: 5 * BytesPerMB}}

			require.NoError(t, ValidateUploadBodyLimit(srvCfg, objCfg))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ボディ上限がアップロード上限と同値の場合、ErrBodyLimitBelowMaxUploadBytesを返す", func(t *testing.T) {
			t.Parallel()

			srvCfg := ServerConfig{env: serverEnv{BodyLimitMB: 5}}
			objCfg := ObjectStorageConfig{env: objectStorageEnv{MaxUploadBytes: 5 * BytesPerMB}}

			err := ValidateUploadBodyLimit(srvCfg, objCfg)
			require.ErrorIs(t, err, ErrBodyLimitBelowMaxUploadBytes)
		})
	})
}

func Test_isActiveExporter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("exporter名が指定されている場合、trueを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isActiveExporter("otlp"))
		})

		t.Run("未設定を表す空文字の場合、falseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isActiveExporter(""))
		})

		t.Run("明示的な無効化を表すnoneの場合、falseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isActiveExporter(exporterNone))
		})

		t.Run("noneと大文字小文字だけが異なる場合、falseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isActiveExporter("NoNe"))
		})
	})
}

func Test_isHostNameOrIP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドットを含むホスト名", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isHostNameOrIP("db-1.example.invalid"))
		})

		t.Run("下線を含むサービス名", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isHostNameOrIP("db_primary"))
		})

		t.Run("IPv4 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isHostNameOrIP("192.0.2.1"))
		})

		t.Run("括弧の無い IPv6 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isHostNameOrIP("2001:db8::1"))
		})

		t.Run("ゾーン付きの IPv6 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isHostNameOrIP("fe80::1%eth0"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP(""))
		})

		t.Run("括弧付きの IPv6 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("[2001:db8::1]"))
		})

		t.Run("ポートを含むホスト名", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("db.invalid:5432"))
		})

		t.Run("ポートを含む括弧付きの IPv6 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("[2001:db8::1]:5432"))
		})

		t.Run("カンマで並べた複数のホスト", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("db1.invalid,db2.invalid"))
		})

		t.Run("ソケットのパス", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("/var/run/postgresql"))
		})

		t.Run("ユーザー名を含む値", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("app@db.invalid"))
		})

		t.Run("空白を含む値", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("db invalid"))
		})

		t.Run("改行で終わる値", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("db.invalid\n"))
		})

		t.Run("ゾーンに区切り文字を含む IPv6 アドレス", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isHostNameOrIP("fe80::1%eth0/app"))
		})
	})
}
