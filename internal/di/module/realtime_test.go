package module

import (
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	realtimeinfra "go-boilerplate/internal/infrastructure/realtime"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/mock/gomock"
)

// realtimeDeps は、realtime module の graph 検証に要る下位モジュール群です（clock は infrastructure 側の module）。
// stream handler の登録に要る *echo.Echo だけは server module の代わりにここで供給します。
func realtimeDeps() []fx.Option {
	return append(commonDeps(), clockModule(), realtimeModule(), fx.Provide(echo.New))
}

// realtimeRunDeps は、constructor を実際に走らせて value group を集めるための依存です。
// ObservabilityModule / DatabaseModule は global（prometheus の既定 registry）へ触るため、並列テストと
// 競合する。ここで構築する値が要る依存だけを、test 用の実装で直接差し込む。
func realtimeRunDeps(t *testing.T) fx.Option {
	t.Helper()

	cfg := config.MockConfigForTest(t)

	return fx.Options(
		lifecycle.Module(), clockModule(), realtimeModule(),
		fx.Provide(func() config.ApplicationConfig { return config.NewApplicationConfig(cfg) }),
		fx.Provide(func() config.EndpointConfig { return config.NewEndpointConfig(cfg) }),
		fx.Provide(func() config.RealtimeConfig { return config.NewRealtimeConfig(cfg) }),
		fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
		fx.Provide(func() observability.TracerFactory { return observability.NewNoopTracerFactory(t) }),
		fx.Provide(func() *otelhttpclient.OutboundHTTPClient { return otelhttpclient.NewDisabledOutboundHTTPClient(true) }),
		fx.Provide(echo.New),
		fx.Replace(testFanout(t)),
		// 計装は MeterProvider を要るが、ObservabilityModule は global の registry を触るため
		// 並列テストと競合する。noop の実体で差し替えて構築子ごと迂回する。
		fx.Replace(otelmetrics.NewNoopRealtimeMetrics(t)),
	)
}

func Test_realtimeModule_GraphIsValid(t *testing.T) {
	t.Parallel()

	validateGraph(t, realtimeDeps()...)
}

func Test_realtimeModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 つの store と機構側 usecase と StreamTicket scheme の認証器を提供する", func(t *testing.T) {
			t.Parallel()

			var (
				log      rt.EventLogStore
				tickets  rt.StreamTicketStore
				leases   rt.InstanceLeaseStore
				secrets  rt.SecretGenerator
				cursor   ucrealtime.CursorValidator
				issuer   ucrealtime.TicketIssuer
				verifier ucrealtime.TicketVerifier
			)

			validateGraph(
				t,
				append(
					realtimeDeps(),
					fx.Populate(&log, &tickets, &leases, &secrets, &cursor, &issuer, &verifier),
				)...,
			)

			// value group は空でも解決するため、group への登録は実体を集めて数える。
			schemes := collectGroup[oapiauth.SchemeAuthenticator](t, `group:"oapi.security.schemes"`, realtimeRunDeps(t))
			assert.Len(t, schemes, 1)
		})

		t.Run("fan-out の publish 側・受信側・lifecycle の参加者を提供する", func(t *testing.T) {
			t.Parallel()

			var (
				notifier  rt.RevocationNotifier
				revoker   ucrealtime.AccessRevoker
				id        rt.InstanceID
				attrs     realtimeinfra.AttributesBuilder
				sub       rt.InstanceSubscription
				keeper    ucrealtime.LeaseKeeper
				engine    *ctrlrealtime.Engine
				heartbeat *ctrlrealtime.Heartbeat
			)

			validateGraph(t, append(realtimeDeps(),
				fx.Populate(&notifier, &revoker, &id, &attrs, &sub, &keeper, &engine, &heartbeat))...)

			// value group は空でも解決するため、参加者は実体を集めて名前まで見る。
			deps := realtimeRunDeps(t)
			probes := collectGroup[hook.StartupProbe](t, `group:"serve.startup"`, deps)
			provisioners := collectGroup[hook.Provisioner](t, `group:"serve.provisioners"`, deps)
			runners := collectGroup[hook.Runner](t, `group:"serve.runners"`, deps)
			drainers := collectGroup[hook.Drainer](t, `group:"serve.drainers"`, deps)

			require.Len(t, probes, 1)
			require.Len(t, provisioners, 1)
			require.Len(t, runners, 2)
			require.Len(t, drainers, 1)
			assert.Equal(t, realtimeParticipantName, probes[0].Name)
			assert.Equal(t, realtimeParticipantName, provisioners[0].Name)
			assert.ElementsMatch(t, []string{"realtime-consumer", "realtime-heartbeat"}, []string{runners[0].Name, runners[1].Name})
			assert.Equal(t, realtimeParticipantName+"-stream", drainers[0].Name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配線では EventLogStore が解決できずグラフ検証に失敗する", func(t *testing.T) {
			t.Parallel()

			var log rt.EventLogStore

			opts := append(commonDeps(), fx.Populate(&log), fx.NopLogger)
			require.Error(t, fx.ValidateApp(opts...))
		})
	})
}

func Test_provideRealtimeClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定の endpoint と資格情報からクライアントを組み立てる", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t)
			c, err := provideRealtimeClient(
				config.NewRealtimeConfig(
					mock,
				),
				config.NewEndpointConfig(mock),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)
			require.NoError(t, err)
			assert.Nil(t, c.Options().BaseEndpoint, "テスト設定の endpoint は空＝SDK 既定の解決")
			assert.Equal(t, config.NewRealtimeConfig(mock).Region(), c.Options().Region)
		})
	})
}

func Test_provideStreamTicketStore(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	assert.NotNil(t, provideStreamTicketStore(testkit.NewTestClient(t), cfg, observability.NewNoopTracerFactory(t)))
}

func Test_provideRealtimeSecretGenerator(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, provideRealtimeSecretGenerator())
}

func Test_provideTicketIssuer(t *testing.T) {
	t.Parallel()

	provide := func(t *testing.T, root config.Config) (ucrealtime.TicketIssuer, error) {
		t.Helper()

		store := provideStreamTicketStore(
			testkit.NewTestClient(t), config.NewRealtimeConfig(root), observability.NewNoopTracerFactory(t),
		)

		return provideTicketIssuer(
			config.NewServerConfig(root), store, provideRealtimeSecretGenerator(),
			mock_clock.NewMockClock(gomock.NewController(t)), observability.NewNoopTracerFactory(t),
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制限時間が上限ちょうどの設定で組み立てる", func(t *testing.T) {
			t.Parallel()

			root := config.MockConfigForTest(t)
			require.Equal(t, ucrealtime.MaxIssueRequestTimeout, config.NewServerConfig(root).RequestTimeout())

			issuer, err := provide(t, root)

			require.NoError(t, err)
			assert.NotNil(t, issuer)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制限時間が上限を超える設定では組み立てに失敗する", func(t *testing.T) {
			t.Parallel()

			issuer, err := provide(t, config.MockConfigForTest(t, func(in *config.Loader) {
				in.Server.RequestTimeout = ucrealtime.MaxIssueRequestTimeout + time.Second
			}))

			require.ErrorIs(t, err, ErrIssueRequestTimeoutOutOfRange)
			assert.Nil(t, issuer)
		})
	})
}

func TestServeRealtimeModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("serve から呼ぶ入口が realtime module の graph を返す", func(t *testing.T) {
			t.Parallel()

			validateGraph(t, append(commonDeps(),
				clockModule(), ServeRealtimeModule(), fx.Provide(echo.New),
			)...)
		})
	})
}

func Test_provideRealtimeHealth(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fan-out は健全な状態から始まる", func(t *testing.T) {
			t.Parallel()

			health := provideRealtimeHealth(mock_rt.NewMockEventLogStore(gomock.NewController(t)))

			require.NotNil(t, health)
			// 起動直後に縮退を名乗ると、consumer が最初の受信を終えるまで新規接続を全部断ってしまう。
			assert.False(t, health.FanoutDegraded())
		})
	})
}

func Test_provideFanoutObserver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("consumer の観測が同じ Health へ届く", func(t *testing.T) {
			t.Parallel()

			health := provideRealtimeHealth(mock_rt.NewMockEventLogStore(gomock.NewController(t)))

			provideFanoutObserver(health).ObserveFanout(xerrors.New("receive failed"))

			// 別の実体を返すと、engine が観測しても /ready と SSE の判定が変わらない。
			assert.True(t, health.FanoutDegraded())
		})
	})
}

func Test_provideRealtimeReadinessProbe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subsystem 名で Health の判定を /ready へ出す", func(t *testing.T) {
			t.Parallel()

			log := mock_rt.NewMockEventLogStore(gomock.NewController(t))
			log.EXPECT().Latest(gomock.Any(), gomock.Any()).Return(rt.DeliveryEvent{}, false, apperror.ErrUnavailable)

			probe := provideRealtimeReadinessProbe(provideRealtimeHealth(log))

			assert.Equal(t, ucrealtime.SubsystemName, probe.Name)
			// 別の判定を渡すと、起動時 probe と /ready で「到達できる」の意味がずれる。
			require.ErrorIs(t, probe.Check(t.Context()), apperror.ErrUnavailable)
		})
	})
}
