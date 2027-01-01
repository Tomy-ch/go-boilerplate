package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOperatingSystemConfig_TimeZone(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("タイムゾーンを取得できる", func(t *testing.T) {
			t.Parallel()
			os := MockConfigForTest(t).os
			assert.Equal(t, expectedOSTimeZone, os.TimeZone())
		})
	})
}

func TestServerConfig_Host(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ホストを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerHost, server.Host())
		})
	})
}

func TestServerConfig_Port(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ポートを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerPort, server.Port())
		})
	})
}

func TestServerConfig_ReadHeaderTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ヘッダー読み取りタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerReadHeaderTimeout, server.ReadHeaderTimeout())
		})
	})
}

func TestServerConfig_ReadTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("読み取りタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerReadTimeout, server.ReadTimeout())
		})
	})
}

func TestServerConfig_WriteTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("書き込みタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerWriteTimeout, server.WriteTimeout())
		})
	})
}

func TestServerConfig_IdleTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アイドルタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerIdleTimeout, server.IdleTimeout())
		})
	})
}

func TestServerConfig_BodyLimitMB(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ボディ上限MBを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerBodyLimitMB, server.BodyLimitMB())
		})
	})
}

func TestServerConfig_RequestTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("リクエストタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			server := MockConfigForTest(t).server
			assert.Equal(t, expectedServerRequestTimeout, server.RequestTimeout())
		})
	})
}

func TestMetricsConfig_Host(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ホストを取得できる", func(t *testing.T) {
			t.Parallel()
			metrics := MockConfigForTest(t).metrics
			assert.Equal(t, expectedMetricsHost, metrics.Host())
		})
	})
}

func TestMetricsConfig_Port(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ポートを取得できる", func(t *testing.T) {
			t.Parallel()
			metrics := MockConfigForTest(t).metrics
			assert.Equal(t, expectedMetricsPort, metrics.Port())
		})
	})
}

func TestMetricsConfig_UserName(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ユーザー名を取得できる", func(t *testing.T) {
			t.Parallel()
			metrics := MockConfigForTest(t).metrics
			assert.Equal(t, expectedMetricsUserName, metrics.UserName())
		})
	})
}

func TestMetricsConfig_Password(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("パスワードを取得できる", func(t *testing.T) {
			t.Parallel()
			metrics := MockConfigForTest(t).metrics
			assert.Equal(t, expectedMetricsPassword, metrics.Password())
		})
	})
}

func TestObservabilityConfig_TracesExporter(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("trace exporter の設定値を加工せずに取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.TracesExporter = " trace " })
			assert.Equal(t, " trace ", NewObservabilityConfig(cfg).TracesExporter())
		})
	})
}

func TestObservabilityConfig_MetricsExporter(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("metric exporter の設定値を加工せずに取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.MetricsExporter = " metric " })
			assert.Equal(t, " metric ", NewObservabilityConfig(cfg).MetricsExporter())
		})
	})
}

func TestObservabilityConfig_LogsExporter(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("log exporter の設定値を加工せずに取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.LogsExporter = " log " })
			assert.Equal(t, " log ", NewObservabilityConfig(cfg).LogsExporter())
		})
	})
}

func TestObservabilityConfig_TracesEnabled(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("trace exporter が有効値なら有効を取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.True(t, observability.TracesEnabled())
		})
		t.Run("trace exporter が none なら無効を取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.TracesExporter = "none" })
			assert.False(t, NewObservabilityConfig(cfg).TracesEnabled())
		})
	})
}

func TestObservabilityConfig_MetricsEnabled(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("metric exporter が有効値なら有効を取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.True(t, observability.MetricsEnabled())
		})
		t.Run("metric exporter が none なら無効を取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.MetricsExporter = "none" })
			assert.False(t, NewObservabilityConfig(cfg).MetricsEnabled())
		})
	})
}

func TestObservabilityConfig_LogsEnabled(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("log exporter が有効値なら有効を取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.True(t, observability.LogsEnabled())
		})
		t.Run("log exporter が none なら無効を取得できる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.LogsExporter = "none" })
			assert.False(t, NewObservabilityConfig(cfg).LogsEnabled())
		})
	})
}

func TestObservabilityConfig_OTLPProtocol(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("OTLPプロトコルを取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.Equal(t, expectedObservabilityOTLPProtocol, observability.OTLPProtocol())
		})
	})
}

func TestObservabilityConfig_MaskedDBQueryArgs(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("DBクエリ引数マスク設定を取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.Equal(t, expectedObservabilityMaskedDBQueryArgs, observability.MaskedDBQueryArgs())
		})
	})
}

func TestObservabilityConfig_IsTargetStatusCode(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("設定に含まれるステータスコードは対象になる", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.TargetStatusCodes = []int{404, 500} })
			observability := NewObservabilityConfig(cfg)
			assert.True(t, observability.IsTargetStatusCode(404))
			assert.True(t, observability.IsTargetStatusCode(500))
		})
		t.Run("設定に含まれないステータスコードは対象にならない", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t, func(in *Loader) { in.Observability.TargetStatusCodes = []int{404, 500} })
			assert.False(t, NewObservabilityConfig(cfg).IsTargetStatusCode(503))
		})
		t.Run("対象が 1 つも無い設定では、どのステータスコードも対象にならない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, (ObservabilityConfig{}).IsTargetStatusCode(500))
		})
	})
}

func TestApplicationConfig_Env(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("環境を取得できる", func(t *testing.T) {
			t.Parallel()
			app := MockConfigForTest(t).app
			assert.Equal(t, expectedApplicationEnv, app.Env())
		})
	})
}

func TestApplicationConfig_Name(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名前を取得できる", func(t *testing.T) {
			t.Parallel()
			app := MockConfigForTest(t).app
			assert.Equal(t, expectedApplicationName, app.Name())
		})
	})
}

func TestApplicationConfig_Mode(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("モードを取得できる", func(t *testing.T) {
			t.Parallel()
			app := MockConfigForTest(t).app
			assert.Equal(t, expectedApplicationMode, app.Mode())
		})
	})
}

func TestApplicationConfig_LogLevel(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ログレベルを取得できる", func(t *testing.T) {
			t.Parallel()
			app := MockConfigForTest(t).app
			assert.Equal(t, expectedApplicationLogLevel, app.LogLevel())
		})
	})
}

func TestApplicationConfig_ShutdownTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シャットダウンタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			app := MockConfigForTest(t).app
			assert.Equal(t, expectedAppShutdownTimeout, app.ShutdownTimeout())
		})
	})
}

func TestDatabaseConfig_Host(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ホストを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBHost, database.Host())
		})
	})
}

func TestDatabaseConfig_Port(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ポートを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBPort, database.Port())
		})
	})
}

func TestDatabaseConfig_User(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ユーザーを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBUser, database.User())
		})
	})
}

func TestDatabaseConfig_Password(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("パスワードを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBPassword, database.Password())
		})
	})
}

func TestDatabaseConfig_DBName(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("データベース名を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBName, database.DBName())
		})
	})
}

func TestDatabaseConfig_SSLMode(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("SSLモードを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBSSLMode, database.SSLMode())
		})
	})
}

func TestDatabaseConfig_PingTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Pingタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBPingTimeout, database.PingTimeout())
		})
	})
}

func TestDatabaseConfig_ExplainEnabled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定しなければ無効", func(t *testing.T) {
			t.Parallel()

			cfg := buildConfig(mockLoader(t), nil)
			assert.False(t, NewDatabaseConfig(cfg).ExplainEnabled())
		})

		t.Run("設定された有効フラグを返す", func(t *testing.T) {
			t.Parallel()

			loader := mockLoader(t)
			loader.Database.ExplainEnabled = true
			cfg := buildConfig(loader, nil)
			assert.True(t, NewDatabaseConfig(cfg).ExplainEnabled())
		})
	})
}

func TestDatabaseConfig_ExplainUntil(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が指定されていなければ空を返す", func(t *testing.T) {
			t.Parallel()
			cfg := buildConfig(mockLoader(t), nil)
			assert.Empty(t, NewDatabaseConfig(cfg).ExplainUntil())
		})

		t.Run("設定された期限を返す", func(t *testing.T) {
			t.Parallel()
			loader := mockLoader(t)
			loader.Database.ExplainUntil = "2027-01-02T00:00:00Z"
			assert.Equal(t, loader.Database.ExplainUntil, NewDatabaseConfig(buildConfig(loader, nil)).ExplainUntil())
		})
	})
}

func TestDatabaseConfig_SlowQueryWarnThreshold(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("スロークエリ警告閾値を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBSlowQueryWarnThreshold, database.SlowQueryWarnThreshold())
		})
	})
}

func TestDatabaseConfig_StatementTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("statement_timeout を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBStatementTimeout, database.StatementTimeout())
		})
	})
}

func TestDatabaseConfig_LockTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("lock_timeout を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBLockTimeout, database.LockTimeout())
		})
	})
}

func TestDatabaseConfig_TxMaxRetries(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("トランザクションリトライ最大試行回数を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBTxMaxRetries, database.TxMaxRetries())
		})
	})
}

func TestDatabaseConfig_TxRetryBaseBackoff(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("トランザクションリトライbackoff初期値を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBTxRetryBaseBackoff, database.TxRetryBaseBackoff())
		})
	})
}

func TestDatabaseConfig_TxRetryMaxBackoff(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("トランザクションリトライbackoff上限値を取得できる", func(t *testing.T) {
			t.Parallel()
			database := MockConfigForTest(t).database
			assert.Equal(t, expectedDBTxRetryMaxBackoff, database.TxRetryMaxBackoff())
		})
	})
}

func TestDBConnectionConfig_MaxConns(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("最大コネクション数を取得できる", func(t *testing.T) {
			t.Parallel()
			connection := MockConfigForTest(t).dbconnection
			assert.Equal(t, expectedDBMaxConnsInt32, connection.MaxConns())
		})
	})
}

func TestDBConnectionConfig_MinConns(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("最小コネクション数を取得できる", func(t *testing.T) {
			t.Parallel()
			connection := MockConfigForTest(t).dbconnection
			assert.Equal(t, expectedDBMinConnsInt32, connection.MinConns())
		})
	})
}

func TestDBConnectionConfig_MaxLifetime(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("最大ライフタイムを取得できる", func(t *testing.T) {
			t.Parallel()
			connection := MockConfigForTest(t).dbconnection
			assert.Equal(t, expectedDBMaxLifetime, connection.MaxLifetime())
		})
	})
}

func TestDBConnectionConfig_MaxIdleTime(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("最大アイドル時間を取得できる", func(t *testing.T) {
			t.Parallel()
			connection := MockConfigForTest(t).dbconnection
			assert.Equal(t, expectedDBMaxIdleTime, connection.MaxIdleTime())
		})
	})
}

func TestSecurityConfig_AllowedOrigins(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("許可オリジンを取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, strings.Split(expectedAllowedOrigins, ","), security.AllowedOrigins())
		})
	})
}

func TestSecurityConfig_ContentTypeNosniff(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ContentTypeNosniffを取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedContentTypeNosniff, security.ContentTypeNosniff())
		})
	})
}

func TestSecurityConfig_XFrameOptions(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("XFrameOptionsを取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedXFrameOptions, security.XFrameOptions())
		})
	})
}

func TestSecurityConfig_HSTSMaxAge(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("HSTS最大期間を取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedHSTSMaxAge, security.HSTSMaxAge())
		})
	})
}

func TestSecurityConfig_HSTSExcludeSubdomains(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("HSTSサブドメイン除外設定を取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedHSTSExcludeSubdomains, security.HSTSExcludeSubdomains())
		})
	})
}

func TestSecurityConfig_HSTSPreloadEnabled(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("HSTSプリロード有効設定を取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedHSTSPreloadEnabled, security.HSTSPreloadEnabled())
		})
	})
}

func TestSecurityConfig_ReferrerPolicy(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("リファラーポリシーを取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedReferrerPolicy, security.ReferrerPolicy())
		})
	})
}

func TestSecurityConfig_CrossOriginResourcePolicy(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Cross-Origin-Resource-Policyの値を取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedCrossOriginResourcePolicy, security.CrossOriginResourcePolicy())
		})
	})
}

func TestSecureCookieConfig_SameSite(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("SameSite属性を取得できる", func(t *testing.T) {
			t.Parallel()
			secureCookie := MockConfigForTest(t).secureCookie
			assert.Equal(t, expectedSecureCookieSameSite, secureCookie.SameSite())
		})
	})
}

func TestSecureCookieConfig_Domain(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ドメインを取得できる", func(t *testing.T) {
			t.Parallel()
			secureCookie := MockConfigForTest(t).secureCookie
			assert.Equal(t, expectedSecureCookieDomain, secureCookie.Domain())
		})
	})
}

func TestWorkerConfig_Concurrency(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("並行実行数を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerConcurrency, worker.Concurrency())
		})
	})
}

func TestWorkerConfig_MaxInFlight(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("最大インフライト数を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerMaxInFlight, worker.MaxInFlight())
		})
	})
}

func TestWorkerConfig_BatchSize(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("バッチサイズを取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerBatchSize, worker.BatchSize())
		})
	})
}

func TestWorkerConfig_ExtendInterval(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Extend周期を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerExtendInterval, worker.ExtendInterval())
		})
	})
}

func TestWorkerConfig_DrainTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ドレインタイムアウトを取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerDrainTimeout, worker.DrainTimeout())
		})
	})
}

func TestWorkerConfig_ReceiveCountWarnThreshold(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("再配送回数の警告閾値を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerReceiveCountWarnThreshold, worker.ReceiveCountWarnThreshold())
		})
	})
}

func TestWorkerConfig_CircuitFailureThreshold(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("サーキット失敗閾値を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerCircuitFailureThreshold, worker.CircuitFailureThreshold())
		})
	})
}

func TestWorkerConfig_CircuitOpenBackoffInitial(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("サーキットOpen初回backoffを取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerCircuitOpenBackoffInitial, worker.CircuitOpenBackoffInitial())
		})
	})
}

func TestWorkerConfig_CircuitOpenBackoffMax(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("サーキットOpen backoff上限を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerCircuitOpenBackoffMax, worker.CircuitOpenBackoffMax())
		})
	})
}

func TestWorkerConfig_CircuitHalfOpenProbe(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Half-open試行数を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerCircuitHalfOpenProbe, worker.CircuitHalfOpenProbe())
		})
	})
}

func TestWorkerConfig_HealthListenAddr(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("health listener待ち受けアドレスを取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerHealthListenAddr, worker.HealthListenAddr())
		})
	})
}

func TestWorkerConfig_ProgressStaleAfter(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("進捗停滞判定時間を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerProgressStaleAfter, worker.ProgressStaleAfter())
		})
	})
}

func TestWorkerConfig_NackBackoffInitial(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Nack初回backoffを取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerNackBackoffInitial, worker.NackBackoffInitial())
		})
	})
}

func TestWorkerConfig_NackBackoffMax(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Nack backoff上限を取得できる", func(t *testing.T) {
			t.Parallel()
			worker := MockConfigForTest(t).worker
			assert.Equal(t, expectedWorkerNackBackoffMax, worker.NackBackoffMax())
		})
	})
}

func TestOutboxConfig_Publisher(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("publish 先の種別を取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxPublisher, outbox.Publisher())
		})
	})
}

func TestOutboxConfig_QueueRegion(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("リージョンを取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxQueueRegion, outbox.QueueRegion())
		})
	})
}

func TestOutboxConfig_QueueURL(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("publish 先キューの URL を取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxQueueURL, outbox.QueueURL())
		})
	})
}

func TestOutboxConfig_QueueAccessKeyID(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アクセスキー ID を取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxQueueAccessKeyID, outbox.QueueAccessKeyID())
		})
	})
}

func TestOutboxConfig_QueueSecretAccessKey(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シークレットアクセスキーを取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxQueueSecretAccessKey, outbox.QueueSecretAccessKey())
		})
	})
}

func TestOutboxConfig_PollInterval(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ポーリング間隔を取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxPollInterval, outbox.PollInterval())
		})
	})
}

func TestOutboxConfig_ErrorBackoff(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("エラーbackoffを取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxErrorBackoff, outbox.ErrorBackoff())
		})
	})
}

func TestOutboxConfig_BatchSize(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("バッチサイズを取得できる", func(t *testing.T) {
			t.Parallel()
			outbox := MockConfigForTest(t).outbox
			assert.Equal(t, expectedOutboxBatchSize, outbox.BatchSize())
		})
	})
}

func TestAuthConfig_Issuer(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("issuerを取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthIssuer, auth.Issuer())
		})
	})
}

func TestAuthConfig_Audience(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("audienceを取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthAudience, auth.Audience())
		})
	})
}

func TestAuthConfig_AllowedAlgorithms(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("許可アルゴリズムを取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthAllowedAlgorithms, auth.AllowedAlgorithms())
		})
	})
}

func TestAuthConfig_ClockSkew(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("クロックスキューを取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthClockSkew, auth.ClockSkew())
		})
	})
}

func TestAuthConfig_JWKSCacheTTL(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("JWKSキャッシュTTLを取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthJWKSCacheTTL, auth.JWKSCacheTTL())
		})
	})
}

func TestAuthConfig_DiscoveryTTL(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("discovery TTL を取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthDiscoveryTTL, auth.DiscoveryTTL())
		})
	})
}

func TestAuthConfig_UnknownKidCooldown(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("未知 kid cooldown を取得できる", func(t *testing.T) {
			t.Parallel()
			auth := MockConfigForTest(t).auth
			assert.Equal(t, expectedAuthUnknownKidCooldown, auth.UnknownKidCooldown())
		})
	})
}

func TestApplicationConfig_IsProductionMode(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("本番環境モードの場合", func(t *testing.T) {
			t.Parallel()
			cfg := Config{}
			cfg.app.env.Mode = ProductionMode
			assert.True(t, cfg.app.IsProductionMode())
		})

		t.Run("開発環境モードの場合", func(t *testing.T) {
			t.Parallel()
			cfg := Config{}
			cfg.app.env.Mode = DevelopmentMode
			assert.False(t, cfg.app.IsProductionMode())
		})
	})
}

func TestApplicationConfig_IsDevelopmentMode(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("開発環境モードの場合", func(t *testing.T) {
			t.Parallel()
			cfg := Config{}
			cfg.app.env.Mode = DevelopmentMode
			assert.True(t, cfg.app.IsDevelopmentMode())
		})

		t.Run("本番環境モードの場合", func(t *testing.T) {
			t.Parallel()
			cfg := Config{}
			cfg.app.env.Mode = ProductionMode
			assert.False(t, cfg.app.IsDevelopmentMode())
		})
	})
}

func TestSecurityConfig_CIDR(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("CIDRを取得できる", func(t *testing.T) {
			t.Parallel()
			security := MockConfigForTest(t).security
			assert.Equal(t, expectedCIDR, security.CIDR())
		})

		t.Run("cidrがnilの場合_nilを返す", func(t *testing.T) {
			t.Parallel()
			s := SecurityConfig{}
			assert.Nil(t, s.CIDR())
		})
	})
}

func TestSecureCookieConfig_Secure(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Secure属性を取得できる", func(t *testing.T) {
			t.Parallel()
			secureCookie := MockConfigForTest(t).secureCookie
			assert.Equal(t, expectedSecureCookieSecure, secureCookie.Secure())
		})

		t.Run("secureがnilの場合_nilを返す", func(t *testing.T) {
			t.Parallel()
			s := SecureCookieConfig{}
			assert.Nil(t, s.Secure())
		})
	})
}

func TestObservabilityConfig_Enabled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("いずれかの exporter が有効値なら全体有効を取得できる", func(t *testing.T) {
			t.Parallel()
			observability := MockConfigForTest(t).observability
			assert.True(t, observability.Enabled())
		})

		t.Run("全部otlpなら全て有効", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "otlp", MetricsExporter: "otlp", LogsExporter: "otlp"}}
			assert.True(t, o.TracesEnabled())
			assert.True(t, o.MetricsEnabled())
			assert.True(t, o.LogsEnabled())
			assert.True(t, o.Enabled())
		})

		t.Run("traceのみ有効", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "otlp", MetricsExporter: "", LogsExporter: ""}}
			assert.True(t, o.TracesEnabled())
			assert.False(t, o.MetricsEnabled())
			assert.False(t, o.LogsEnabled())
			assert.True(t, o.Enabled())
		})

		t.Run("metricのみ有効", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "", MetricsExporter: "otlp", LogsExporter: ""}}
			assert.False(t, o.TracesEnabled())
			assert.True(t, o.MetricsEnabled())
			assert.False(t, o.LogsEnabled())
			assert.True(t, o.Enabled())
		})

		t.Run("logのみ有効", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "", MetricsExporter: "", LogsExporter: "otlp"}}
			assert.False(t, o.TracesEnabled())
			assert.False(t, o.MetricsEnabled())
			assert.True(t, o.LogsEnabled())
			assert.True(t, o.Enabled())
		})

		t.Run("全部空なら無効", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "", MetricsExporter: "", LogsExporter: ""}}
			assert.False(t, o.TracesEnabled())
			assert.False(t, o.MetricsEnabled())
			assert.False(t, o.LogsEnabled())
			assert.False(t, o.Enabled())
		})

		t.Run("noneは無効として扱う", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "none", MetricsExporter: "none", LogsExporter: "none"}}
			assert.False(t, o.TracesEnabled())
			assert.False(t, o.MetricsEnabled())
			assert.False(t, o.LogsEnabled())
			assert.False(t, o.Enabled())
		})

		t.Run("大文字NONEも無効として扱う", func(t *testing.T) {
			t.Parallel()
			o := ObservabilityConfig{env: observabilityEnv{TracesExporter: "NONE", MetricsExporter: "None", LogsExporter: "nOnE"}}
			assert.False(t, o.TracesEnabled())
			assert.False(t, o.MetricsEnabled())
			assert.False(t, o.LogsEnabled())
			assert.False(t, o.Enabled())
		})
	})
}

func TestNewOperatingSystemConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する OS 設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.os, NewOperatingSystemConfig(cfg))
		})
	})
}

func TestNewApplicationConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するアプリケーション設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.app, NewApplicationConfig(cfg))
		})
	})
}

func TestNewServerConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するサーバー設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.server, NewServerConfig(cfg))
		})
	})
}

func TestNewMetricsConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するメトリクス設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.metrics, NewMetricsConfig(cfg))
		})
	})
}

func TestNewObservabilityConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するオブザーバビリティ設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.observability, NewObservabilityConfig(cfg))
		})
	})
}

func TestNewDatabaseConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するデータベース設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.database, NewDatabaseConfig(cfg))
		})
	})
}

func TestNewDBConnectionConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するDBコネクション設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.dbconnection, NewDBConnectionConfig(cfg))
		})
	})
}

func TestNewSecurityConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するセキュリティ設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.security, NewSecurityConfig(cfg))
		})
	})
}

func TestNewSecureCookieConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するセキュアクッキー設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.secureCookie, NewSecureCookieConfig(cfg))
		})
	})
}

func TestNewWorkerConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する worker 設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.worker, NewWorkerConfig(cfg))
		})
	})
}

func TestNewConsumerQueueConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する consumer キュー設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.consumerQueue, NewConsumerQueueConfig(cfg))
		})
	})
}

func TestConsumerQueueConfig_Region(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("署名に用いるリージョンを取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueRegion, consumerQueue.Region())
		})
	})
}

func TestConsumerQueueConfig_URL(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("consume 対象キューの URL を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueURL, consumerQueue.URL())
		})
	})
}

func TestConsumerQueueConfig_DLQURL(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("滞留量を収集する DLQ の URL を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueDLQURL, consumerQueue.DLQURL())
		})
	})
}

func TestConsumerQueueConfig_AccessKeyID(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アクセスキー ID を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueAccessKeyID, consumerQueue.AccessKeyID())
		})
	})
}

func TestConsumerQueueConfig_SecretAccessKey(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シークレットアクセスキーを取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueSecretAccessKey, consumerQueue.SecretAccessKey())
		})
	})
}

func TestConsumerQueueConfig_MaxMessages(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("1 回の受信で取得する最大件数を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueMaxMessagesInt32, consumerQueue.MaxMessages())
		})
	})
}

func TestConsumerQueueConfig_WaitTimeSeconds(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("long-poll の待機秒数を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueWaitTimeSecondsInt32, consumerQueue.WaitTimeSeconds())
		})
	})
}

func TestConsumerQueueConfig_VisibilityTimeout(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("可視性タイムアウト秒数を取得できる", func(t *testing.T) {
			t.Parallel()
			consumerQueue := MockConfigForTest(t).consumerQueue
			assert.Equal(t, expectedConsumerQueueVisibilityTimeoutInt32, consumerQueue.VisibilityTimeout())
		})
	})
}

func TestNewOutboxConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する outbox 設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.outbox, NewOutboxConfig(cfg))
		})
	})
}

func TestNewAuthConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する認証設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.auth, NewAuthConfig(cfg))
		})
	})
}

func TestNewObjectStorageConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持するオブジェクトストレージ設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.objectStorage, NewObjectStorageConfig(cfg))
		})
	})
}

func TestObjectStorageConfig_Region(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("リージョンを取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageRegion, objectStorage.Region())
		})
	})
}

func TestObjectStorageConfig_Bucket(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("バケット名を取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageBucket, objectStorage.Bucket())
		})
	})
}

func TestObjectStorageConfig_AccessKeyID(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アクセスキーIDを取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageAccessKeyID, objectStorage.AccessKeyID())
		})
	})
}

func TestObjectStorageConfig_SecretAccessKey(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シークレットアクセスキーを取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageSecretAccessKey, objectStorage.SecretAccessKey())
		})
	})
}

func TestObjectStorageConfig_UsePathStyle(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("path-styleアクセス設定を取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageUsePathStyle, objectStorage.UsePathStyle())
		})
	})
}

func TestObjectStorageConfig_MaxUploadBytes(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アップロード最大バイト数を取得できる", func(t *testing.T) {
			t.Parallel()
			objectStorage := MockConfigForTest(t).objectStorage
			assert.Equal(t, expectedObjectStorageMaxUploadBytes, objectStorage.MaxUploadBytes())
		})
	})
}

func TestEndpointConfig_OTLP(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("OTLPの送出先を取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointOTLP, endpoint.OTLP())
		})
	})
}

func TestEndpointConfig_JWKS(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("JWKSの取得先を取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointJWKS, endpoint.JWKS())
		})
	})
}

func TestEndpointConfig_ObjectStorage(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("オブジェクトストレージのエンドポイントを取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointObjectStorage, endpoint.ObjectStorage())
		})
	})
}

func TestEndpointConfig_Outbox(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("outboxの送出先を取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointOutbox, endpoint.Outbox())
		})
	})
}

func TestEndpointConfig_OutboxQueue(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("publish端のSQS互換エンドポイントを取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointOutboxQueue, endpoint.OutboxQueue())
		})
	})
}

func TestEndpointConfig_ConsumerQueue(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("consume端のSQS互換エンドポイントを取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointConsumerQueue, endpoint.ConsumerQueue())
		})
	})
}

// sample-api:begin
func TestEndpointConfig_ExchangeRate(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("為替レートサービスのベースURLを取得できる", func(t *testing.T) {
			t.Parallel()
			endpoint := MockConfigForTest(t).endpoint
			assert.Equal(t, expectedEndpointExchangeRate, endpoint.ExchangeRate())
		})
	})
}

// sample-api:end

func TestNewEndpointConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する接続先設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.endpoint, NewEndpointConfig(cfg))
		})
	})
}

func TestNewRealtimeConfig(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Config が保持する Realtime Delivery の store 設定を返す", func(t *testing.T) {
			t.Parallel()
			cfg := MockConfigForTest(t)
			assert.Equal(t, cfg.realtime, NewRealtimeConfig(cfg))
		})
	})
}

func TestRealtimeConfig_Region(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("リージョンを取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeRegion, MockConfigForTest(t).realtime.Region())
		})
	})
}

func TestRealtimeConfig_TableSuffix(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("table 名の末尾に付く環境識別子を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeTableSuffix, MockConfigForTest(t).realtime.TableSuffix())
		})
	})
}

func TestRealtimeConfig_EventLogTable(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("固定名に環境識別子を付けた table 名を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "realtime_event_log_"+expectedRealtimeTableSuffix, MockConfigForTest(t).realtime.EventLogTable())
		})
	})
}

func TestRealtimeConfig_StreamTicketTable(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("固定名に環境識別子を付けた table 名を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "realtime_stream_ticket_"+expectedRealtimeTableSuffix, MockConfigForTest(t).realtime.StreamTicketTable())
		})
	})
}

func TestRealtimeConfig_InstanceLeaseTable(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("固定名に環境識別子を付けた table 名を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "realtime_instance_lease_"+expectedRealtimeTableSuffix, MockConfigForTest(t).realtime.InstanceLeaseTable())
		})
	})
}

func TestRealtimeConfig_Topic(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("topic の識別子を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeTopic, MockConfigForTest(t).realtime.Topic())
		})
	})
}

func TestRealtimeConfig_QueuePrefix(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("instance queue 名の先頭を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeQueuePrefix, MockConfigForTest(t).realtime.QueuePrefix())
		})
	})
}

func TestRealtimeConfig_DLQ(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("DLQ の識別子を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeDLQ, MockConfigForTest(t).realtime.DLQ())
		})
	})
}

func TestRealtimeConfig_AccessKeyID(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("アクセスキー ID を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeAccessKeyID, MockConfigForTest(t).realtime.AccessKeyID())
		})
	})
}

func TestRealtimeConfig_SecretAccessKey(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シークレットアクセスキーを取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeSecretAccessKey, MockConfigForTest(t).realtime.SecretAccessKey())
		})
	})
}

func TestRealtimeConfig_MaxConnections(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("1 instance が同時に保持する SSE 接続数の上限を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeMaxConnections, MockConfigForTest(t).realtime.MaxConnections())
		})
	})
}

func TestRealtimeConfig_ReplayConcurrency(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("replay と catch-up が同時に走る本数の上限を取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedRealtimeReplayConcurrency, MockConfigForTest(t).realtime.ReplayConcurrency())
		})
	})
}

func TestEndpointConfig_Realtime(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Realtime Delivery の store のエンドポイントを取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedEndpointRealtime, MockConfigForTest(t).endpoint.Realtime())
		})
	})
}

func TestEndpointConfig_RealtimePubSub(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Realtime Delivery の fan-out のエンドポイントを取得できる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expectedEndpointRealtimePubSub, MockConfigForTest(t).endpoint.RealtimePubSub())
		})
	})
}
