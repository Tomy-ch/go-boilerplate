package module

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability/provider"
	"go-boilerplate/internal/observability/testkit"
)

// recordedLog は、記録 1 件の見出し行から重大度と本文を、属性行から stacktrace の有無を拾います。
var recordedLog = regexp.MustCompile(`(?m)^scope=\S+ severity=\d+ text="(\w+)" .*body=STRING:"(.*)"$|^  (code\.stacktrace)=`)

func TestLoggingModule_ProvidesLoggerAndFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("fx アプリで Logger と LogFieldBuilder が提供される", func(t *testing.T) {
			t.Parallel()

			var lg logging.Logger
			var lf logging.LogFieldBuilder

			app := fx.New(
				LoggingModule(),
				fx.Provide(func() testing.TB { return t }),
				fx.Provide(config.MockConfigForTest),
				fx.Provide(
					config.NewApplicationConfig,
					config.NewObservabilityConfig,
					config.NewOperatingSystemConfig,
				),
				fx.Provide(func() logging.LogCore { return nil }),
				fx.Provide(func() logging.TraceExtractor { return nil }),
				fx.Populate(&lg, &lf),
				fx.NopLogger,
			)

			require.NoError(t, app.Start(context.Background()))
			t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })
			assert.NotNil(t, lg)
			assert.NotNil(t, lf)
			// basic smoke: calling logger methods should not panic
			assert.NotPanics(t, func() { lg.Info(context.Background(), "test") })
		})
	})
}

func Test_provideLogger(t *testing.T) {
	t.Parallel()

	newAppCfg := func(t *testing.T, mode, level string) *config.ApplicationConfig {
		t.Helper()
		appCfg := config.NewApplicationConfig(config.MockConfigForTest(t, func(in *config.Loader) {
			in.App.Mode = mode
			in.App.LogLevel = level
		}))
		return appCfg
	}

	record := func(t *testing.T, mode, level string) []string {
		t.Helper()

		appCfg := newAppCfg(t, mode, level)
		rec := testkit.NewLogRecorder(t)
		obsCfg := config.NewObservabilityConfig(config.MockConfigForTest(t))
		lg, err := provideLogger(appCfg, provider.NewLogCore(obsCfg, appCfg, rec.LoggerProvider()), nil)
		require.NoError(t, err)
		lg.Debug(t.Context(), "debugの本文")
		lg.Info(t.Context(), "infoの本文")
		lg.Warn(t.Context(), "warnの本文")
		lg.Error(t.Context(), "errorの本文")

		var got []string
		for _, m := range recordedLog.FindAllStringSubmatch(rec.Render(), -1) {
			if m[3] != "" {
				got[len(got)-1] += " " + m[3]

				continue
			}
			got = append(got, m[1]+" "+m[2])
		}

		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本番モードは設定したレベルから出しErrorからstacktraceを付ける", func(t *testing.T) {
			t.Parallel()

			fromInfo := []string{"info infoの本文", "warn warnの本文", "error errorの本文 code.stacktrace"}
			assert.Equal(t, fromInfo, record(t, config.ProductionMode, "info"))
			assert.Equal(t, append([]string{"debug debugの本文"}, fromInfo...), record(t, config.ProductionMode, "debug"))
		})

		t.Run("開発モードは設定したレベルから出しWarnからstacktraceを付ける", func(t *testing.T) {
			t.Parallel()

			fromInfo := []string{"info infoの本文", "warn warnの本文 code.stacktrace", "error errorの本文 code.stacktrace"}
			assert.Equal(t, fromInfo, record(t, config.DevelopmentMode, "info"))
			assert.Equal(t, append([]string{"debug debugの本文"}, fromInfo...), record(t, config.DevelopmentMode, "debug"))
		})

		t.Run("TraceExtractorが返却Loggerへ注入され出力時に呼ばれる", func(t *testing.T) {
			t.Parallel()

			invoked := false
			extract := logging.TraceExtractor(func(context.Context) (string, string, bool) {
				invoked = true
				return "", "", false
			})

			// 出力される（レベル有効な）ログでのみ extract は呼ばれる。出力レベルを debug に
			// して Debug を1回出力し、extract が返却 Logger へ配線されていることを検証する。
			lg, err := provideLogger(newAppCfg(t, config.DevelopmentMode, "debug"), nil, extract)
			require.NoError(t, err)
			require.NotNil(t, lg)

			lg.Debug(context.Background(), "probe")
			assert.True(t, invoked)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正なログレベルはエラーを返す", func(t *testing.T) {
			t.Parallel()
			lg, err := provideLogger(newAppCfg(t, config.ProductionMode, "invalid"), nil, nil)
			require.Error(t, err)
			assert.Nil(t, lg)
		})

		t.Run("未知のモードはエラーを返す", func(t *testing.T) {
			t.Parallel()
			lg, err := provideLogger(newAppCfg(t, "unknown", "info"), nil, nil)
			require.ErrorIs(t, err, errUnknownAppMode)
			assert.Nil(t, lg)
		})
	})
}

func TestLoggingModule(t *testing.T) {
	t.Parallel()

	newApp := func(t *testing.T, logLevel string, targets ...any) *fx.App {
		t.Helper()

		appCfg := config.NewApplicationConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.App.LogLevel = logLevel }))

		return fx.New(
			LoggingModule(),
			fx.Provide(func() testing.TB { return t }),
			fx.Provide(config.MockConfigForTest),
			fx.Provide(config.NewObservabilityConfig, config.NewOperatingSystemConfig),
			fx.Provide(func() *config.ApplicationConfig { return appCfg }),
			fx.Provide(func() logging.LogCore { return nil }),
			fx.Provide(func() logging.TraceExtractor { return nil }),
			fx.Populate(targets...),
			fx.NopLogger,
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("LogFieldBuilder に注入設定のタイムゾーンが反映される", func(t *testing.T) {
			t.Parallel()

			var lf logging.LogFieldBuilder
			app := newApp(t, config.LogLevelInfo, &lf)

			require.NoError(t, app.Start(context.Background()))
			t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })

			require.NotNil(t, lf)
			osCfg := config.NewOperatingSystemConfig(config.MockConfigForTest(t))
			assert.Contains(t,
				lf.BuildHTTPResponseFields(logging.HTTPResponseLogInput{}),
				logging.String(logging.EventTzKey, osCfg.TimeZone()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解釈できない APP_LOG_LEVEL では起動に失敗する", func(t *testing.T) {
			t.Parallel()

			// 既定値へ黙って落とさず、provideLogger のエラーを起動失敗として顕在化させる。
			var lg logging.Logger

			require.Error(t, newApp(t, "verbose", &lg).Start(context.Background()))
		})
	})
}
