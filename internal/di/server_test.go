package di

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	cliserver "go-boilerplate/internal/cli/server"
	"go-boilerplate/internal/cli/stopgrace"
	config "go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/server/hook"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability/provider"
	mock_provider "go-boilerplate/internal/observability/provider/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"
)

func TestNewApplicationCore(t *testing.T) {
	// 一部のサブテストが EnsureRepoRootAndEnv 経由で t.Setenv/t.Chdir を使うため、
	// 親では t.Parallel() を付けない（cwd を変える serial サブテストと並列サブテストの競合を避ける）。
	t.Run("正常系", func(t *testing.T) {
		t.Run("依存グラフの結線が検証を通る", func(t *testing.T) {
			t.Parallel()

			// 本番と同じ fx.WithLogger(NewFxEventLogger) を渡し、ロガー構成子の依存解決も併せて検証する。
			opts := append(applicationCoreOptions(config.Config{}, stopgrace.New(time.Minute)), fx.WithLogger(NewFxEventLogger))
			require.NoError(t, fx.ValidateApp(opts...))
		})

		t.Run("モック DB で全コンストラクタとライフサイクルが起動・停止する", func(t *testing.T) {
			config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
			port := freePort(t)
			t.Setenv("SERVER_PORT", strconv.Itoa(port))

			ctrl := gomock.NewController(t)
			mockDB := mock_driver.NewMockDatabaseDriver(ctrl)

			var closeCalled bool
			mockDB.EXPECT().Close().DoAndReturn(func() error { closeCalled = true; return nil }).AnyTimes()
			mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
			mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

			var serverCfg config.ServerConfig
			app := NewApplicationCore(
				loadConfig(t),
				stopgrace.New(time.Minute),
				fx.Replace(fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver)))),
				realtimeSubstrate(t, ctrl),
				fx.Populate(&serverCfg),
				fx.NopLogger,
			)

			start, stop := NewApplicationServer(app)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			require.NoError(t, start(ctx))
			assert.Equal(t, port, serverCfg.Port())

			stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer stopCancel()
			require.NoError(t, stop(stopCtx))

			// Close が呼ばれた＝モックがグラフに組み込まれ、実 DB(NewDB の Ping)が使われていないことの証左。
			assert.True(t, closeCalled, "db close hook がモックドライバの Close を呼ぶこと")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		//nolint:paralleltest // EnsureRepoRootAndEnv が t.Setenv/t.Chdir を使用するため並列化不可
		t.Run("構築に失敗すると DB と観測を 1 回だけ片付け、その後の停止では片付け直さない", func(t *testing.T) {
			config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

			errBuild := xerrors.New("build failed")
			app := NewApplicationCore(
				loadConfig(t),
				stopgrace.New(time.Minute),
				releasedOnce(t),
				realtimeSubstrate(t, gomock.NewController(t)),
				fx.Invoke(func() error { return errBuild }),
				fx.NopLogger,
			)

			start, stop := NewApplicationServer(app)
			require.ErrorIs(t, start(t.Context()), errBuild)
			require.NoError(t, stop(t.Context()))
		})

		t.Run("HTTP のポートを使えず起動に失敗すると、渡した猶予が始まる", func(t *testing.T) {
			config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
			t.Setenv("SERVER_PORT", strconv.Itoa(occupiedPort(t)))

			grace := stopgrace.New(time.Minute)

			require.ErrorIs(t, startWithMockedDB(t, grace), syscall.EADDRINUSE)
			require.Error(t, grace.StopRequested())
		})

		t.Run("渡した猶予が先に始まっていれば、HTTP のポートを開こうとせずに起動をやめる", func(t *testing.T) {
			config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
			t.Setenv("SERVER_PORT", strconv.Itoa(occupiedPort(t)))

			grace := stopgrace.New(time.Minute)
			grace.Begin()

			assert.Equal(t, grace.StopRequested(), startWithMockedDB(t, grace))
		})
	})
}

// startWithMockedDB は、DB をモックに差し替えた本番のグラフを起動し、その結果を返します。
func startWithMockedDB(t *testing.T, grace *stopgrace.Grace) error {
	t.Helper()

	ctrl := gomock.NewController(t)
	mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
	mockDB.EXPECT().Close().Return(nil).Times(1)
	mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
	mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

	start, _ := NewApplicationServer(NewApplicationCore(
		loadConfig(t),
		grace,
		fx.Replace(fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver)))),
		realtimeSubstrate(t, ctrl),
		fx.NopLogger,
	))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	return start(ctx)
}

// releasedOnce は、DB と観測の停止をモックに差し替え、それぞれちょうど 1 回片付けられることを期待します。
func releasedOnce(t *testing.T) fx.Option {
	t.Helper()

	ctrl := gomock.NewController(t)
	shutdowner := mock_provider.NewMockProviderShutdowner(ctrl)
	shutdowner.EXPECT().Shutdown(gomock.Any()).Return(nil).Times(1)

	mockDB := mock_driver.NewMockDatabaseDriver(ctrl)
	mockDB.EXPECT().Close().Return(nil).Times(1)
	mockDB.EXPECT().Stats().Return(&pgxpool.Stat{}).AnyTimes()
	mockDB.EXPECT().Ping(gomock.Any()).Return(nil).AnyTimes()

	return fx.Replace(
		fx.Annotate(mockDB, fx.As(new(driver.DatabaseDriver))),
		fx.Annotate(shutdowner, fx.As(new(provider.ProviderShutdowner))),
	)
}

// occupiedPort は、テストが終わるまで使用中のポートを返します。
func occupiedPort(t *testing.T) int {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)

	return addr.Port
}

// realtimeSubstrate は、Realtime Delivery の外部依存を IF レベルで差し替えます。
// serve lifecycle（起動時の probe → 受信先の用意 → 常駐処理 → drain → 片付け）は本物のまま、
// DynamoDB と SNS / SQS へ出ていく往復だけが止まります。
//
// 差し替えた型の構築子とその上流（DynamoDB クライアント・fan-out の組み立て）は走りません。
// fx の decorator は元の構築子を呼ばないためで、REALTIME_TOPIC 未設定のような
// 「app.Start より前に落ちる」分岐はここでは露見せず、entrypoint-boot-check が受け持ちます。
//
// 期待は回数で縛らず AnyTimes にします。sample の realtime adapter を消すと runtime ごと
// graph から外れて 1 度も呼ばれなくなるため、回数を固定すると撤去後の世界で落ちます。
// 参加者が実際に走る順序と回数は internal/di/module/realtime_test.go が固定しています。
func realtimeSubstrate(t *testing.T, ctrl *gomock.Controller) fx.Option {
	t.Helper()

	eventLog := mock_realtime.NewMockEventLogStore(ctrl)
	eventLog.EXPECT().Latest(gomock.Any(), gomock.Any()).Return(rt.DeliveryEvent{}, false, nil).AnyTimes()

	tickets := mock_realtime.NewMockStreamTicketStore(ctrl)

	leases := mock_realtime.NewMockInstanceLeaseStore(ctrl)
	leases.EXPECT().Heartbeat(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	leases.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	sub := mock_realtime.NewMockInstanceSubscription(ctrl)
	sub.EXPECT().Provision(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	sub.EXPECT().Teardown(gomock.Any()).Return(nil).AnyTimes()
	// 空を即座に返すと consumer の loop が待たずに回り続けるので、停止まで待たせる。
	sub.EXPECT().Receive(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ int) ([]rt.Notification, error) {
			<-ctx.Done()

			return nil, ctx.Err()
		}).AnyTimes()

	notifier := mock_realtime.NewMockRevocationNotifier(ctrl)

	return fx.Replace(
		fx.Annotate(eventLog, fx.As(new(rt.EventLogStore))),
		fx.Annotate(tickets, fx.As(new(rt.StreamTicketStore))),
		fx.Annotate(leases, fx.As(new(rt.InstanceLeaseStore))),
		fx.Annotate(sub, fx.As(new(rt.InstanceSubscription))),
		fx.Annotate(notifier, fx.As(new(rt.RevocationNotifier))),
	)
}

func Test_serveRealtimeOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結線はマーカー行 1 本に閉じている", func(t *testing.T) {
			t.Parallel()

			// sample の realtime adapter が在れば 1、消えれば 0。撤去後も成り立つ主張にするため
			// 上限で縛ります。
			assert.LessOrEqual(t, len(serveRealtimeOptions()), 1)
		})
	})
}

func Test_serveBaseOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アプリケーションコアは base と Realtime の連結である", func(t *testing.T) {
			t.Parallel()

			// base だけで fx を組めるのは sample 撤去後だけ（撤去前は feature が realtime adapter を要る）なので、
			// 撤去後の graph が起動することは sample-removal-check が受け持ちます。
			cfg := config.Config{}
			grace := stopgrace.New(time.Minute)
			assert.NotEmpty(t, serveBaseOptions(cfg, grace))
			assert.Len(t, applicationCoreOptions(cfg, grace), len(serveBaseOptions(cfg, grace))+len(serveRealtimeOptions()))
		})
	})
}

func TestNewApplicationServer(t *testing.T) {
	t.Parallel()

	// ライフサイクルフックの発火有無で、ラッパーが実際に app.Start / app.Stop を駆動したことを検証する。
	// 空アプリだと start/stop が常に nil を返し、駆動していなくても通ってしまうため。
	newHookedApp := func(started, stopped *bool) *fx.App {
		return fx.New(
			fx.Invoke(func(lc fx.Lifecycle) {
				lc.Append(fx.Hook{
					OnStart: func(context.Context) error { *started = true; return nil },
					OnStop:  func(context.Context) error { *stopped = true; return nil },
				})
			}),
			fx.NopLogger,
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返した start/stop が app のライフサイクルを起動・停止する", func(t *testing.T) {
			t.Parallel()

			var started, stopped bool
			start, stop := NewApplicationServer(newHookedApp(&started, &stopped))
			require.NotNil(t, start)
			require.NotNil(t, stop)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			require.NoError(t, start(ctx))
			assert.True(t, started, "start ラッパーが app.Start を呼びライフサイクルが起動すること")

			stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer stopCancel()
			require.NoError(t, stop(stopCtx))
			assert.True(t, stopped, "stop ラッパーが app.Stop を呼びライフサイクルが停止すること")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストの start は app.Start のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			var started, stopped bool
			start, _ := NewApplicationServer(newHookedApp(&started, &stopped))

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, start(ctx), context.Canceled)
			assert.False(t, started, "起動前に中断されフックへ到達しないこと")
		})
	})
}

func Test_applicationCoreOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("server プロファイル固有のHTTPスタックを結線する", func(t *testing.T) {
			t.Parallel()

			var (
				e   *echo.Echo
				srv *http.Server
			)

			opts := append(applicationCoreOptions(config.Config{}, stopgrace.New(time.Minute)), fx.Populate(&e, &srv), fx.NopLogger)
			require.NoError(t, fx.ValidateApp(opts...))
		})
	})
}

// TestServeStopGrace は、serve の起動フック・Fx の巻き戻しと停止・RunServer が 1 つの猶予を分け合うことを、
// 本物の Fx と起動フックをつないで確かめます。
func TestServeStopGrace(t *testing.T) {
	t.Parallel()

	const (
		grace    = 65 * time.Second
		startup  = 10 * time.Second
		teardown = 40 * time.Second
	)

	var (
		errStart    = xerrors.New("runner failed to start")
		errTeardown = xerrors.New("teardown failed")
		errClose    = xerrors.New("close failed")
	)

	// どのケースも HTTP を開かずに終わる。使用中のポートにしておき、開こうとすれば失敗させる。
	port := occupiedPort(t)

	// closeDependency は、serve の起動フックより先に登録される停止フック（DB の close に当たる）です。
	newApp := func(
		t *testing.T, stopGrace *stopgrace.Grace, closeDependency func(context.Context) error, provisioners ...hook.Provisioner,
	) *fx.App {
		t.Helper()

		cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = port })

		return fx.New(
			fx.NopLogger,
			fx.Invoke(func(lc fx.Lifecycle) { lc.Append(fx.StopHook(closeDependency)) }),
			fx.Invoke(func(lc fx.Lifecycle) {
				hook.RegisterHTTPServerHooks(hook.HTTPServerHooksIn{
					Srv:          &http.Server{ReadHeaderTimeout: time.Second},
					Reg:          lifecycle.NewLifecycleRegistrar(lc),
					Log:          logging.NewTestLogger(t),
					AppCfg:       config.NewApplicationConfig(cfg),
					SecCfg:       config.NewSecurityConfig(cfg),
					SrvCfg:       config.NewServerConfig(cfg),
					OSCfg:        config.NewOperatingSystemConfig(cfg),
					Grace:        stopGrace,
					Provisioners: provisioners,
				})
			}),
		)
	}
	run := func(ctx context.Context, stopGrace *stopgrace.Grace, app *fx.App) error {
		start, stop := NewApplicationServer(app)

		return cliserver.RunServer(ctx, stopGrace, cliserver.AppFuncs{Start: start, Stop: stop})
	}

	failing := hook.Provisioner{Name: "failing", Provision: func(context.Context) error { return errStart }}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の途中のシグナルでは、HTTP を開かず参加者と Fx の停止フックを終えて nil を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())

				var stopped []string
				stopGrace := stopgrace.New(grace)
				app := newApp(t, stopGrace, func(ctx context.Context) error {
					stopped = append(stopped, "fx")

					return ctx.Err()
				}, hook.Provisioner{
					Name: "inbox",
					Provision: func(context.Context) error {
						signal()
						synctest.Wait()

						return nil
					},
					Teardown: func(ctx context.Context) error {
						stopped = append(stopped, "inbox")

						return ctx.Err()
					},
				})

				require.NoError(t, run(ctx, stopGrace, app))
				assert.Equal(t, []string{"inbox", "fx"}, stopped)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参加者の片付けと Fx の巻き戻しが終わってから、すべての失敗を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				closed := false
				stopGrace := stopgrace.New(grace)
				app := newApp(t, stopGrace, func(context.Context) error {
					time.Sleep(time.Second)
					closed = true

					return errClose
				}, hook.Provisioner{
					Name:      "inbox",
					Provision: func(context.Context) error { return nil },
					Teardown:  func(context.Context) error { return errTeardown },
				}, failing)
				err := run(t.Context(), stopGrace, app)

				require.ErrorIs(t, err, errStart)
				require.ErrorIs(t, err, errTeardown)
				require.ErrorIs(t, err, errClose)
				assert.True(t, closed)
			})
		})

		t.Run("起動の途中のシグナルの後に失敗しても、巻き戻しが終わってから返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				tornDown, closed := false, false
				stopGrace := stopgrace.New(grace)
				app := newApp(t, stopGrace, func(ctx context.Context) error { closed = true; return ctx.Err() }, hook.Provisioner{
					Name:      "inbox",
					Provision: func(context.Context) error { signal(); return nil },
					Teardown:  func(ctx context.Context) error { tornDown = true; return ctx.Err() },
				}, failing)
				err := run(ctx, stopGrace, app)

				require.ErrorIs(t, err, errStart)
				require.NotErrorIs(t, err, context.Canceled)
				assert.True(t, tornDown)
				assert.True(t, closed)
			})
		})

		t.Run("起動の途中のシグナルで起動をやめた後の、参加者の片付けと Fx の停止フックの失敗をどちらも返す", func(t *testing.T) {
			t.Parallel()

			stopGrace := stopgrace.New(grace)
			app := newApp(t, stopGrace, func(context.Context) error { return errClose }, hook.Provisioner{
				Name:      "inbox",
				Provision: func(context.Context) error { stopGrace.Begin(); return nil },
				Teardown:  func(context.Context) error { return errTeardown },
			})
			err := run(t.Context(), stopGrace, app)

			require.ErrorIs(t, err, stopGrace.StopRequested())
			require.ErrorIs(t, err, errTeardown)
			require.ErrorIs(t, err, errClose)
		})

		t.Run("起動の途中のシグナルで起動をやめた後に Fx の停止フックが詰まっても、シグナルから猶予 1 回分で返る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				release := make(chan struct{})
				begin := time.Now()
				stopGrace := stopgrace.New(grace)
				app := newApp(t, stopGrace, func(context.Context) error { <-release; return nil }, hook.Provisioner{
					Name:      "inbox",
					Provision: func(context.Context) error { signal(); time.Sleep(startup); return nil },
					Teardown:  func(context.Context) error { return nil },
				})
				err := run(ctx, stopGrace, app)
				elapsed := time.Since(begin)
				close(release)

				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotErrorIs(t, err, syscall.EADDRINUSE)
				assert.Equal(t, grace, elapsed)
			})
		})

		t.Run("片付けで時間を使った後に Fx の巻き戻しが詰まっても、失敗から猶予 1 回分で返る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				closeStarted := make(chan time.Duration, 1)
				begin := time.Now()
				stopGrace := stopgrace.New(grace)
				app := newApp(t, stopGrace, func(context.Context) error {
					closeStarted <- time.Since(begin)
					<-release

					return nil
				}, hook.Provisioner{
					Name:      "inbox",
					Provision: func(context.Context) error { time.Sleep(startup); return nil },
					Teardown:  func(context.Context) error { time.Sleep(teardown); return errTeardown },
				}, failing)
				err := run(t.Context(), stopGrace, app)
				elapsed := time.Since(begin)
				close(release)

				require.ErrorIs(t, err, errStart)
				require.ErrorIs(t, err, errTeardown)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Len(t, closeStarted, 1)
				assert.Equal(t, startup+teardown, <-closeStarted)
				assert.Equal(t, startup+grace, elapsed)
			})
		})
	})
}

func loadConfig(t *testing.T) config.Config {
	t.Helper()

	cfg, err := config.SetUpConfig()
	require.NoError(t, err)

	return cfg
}

func brokenLoggerConfig(t *testing.T) config.Config {
	t.Helper()

	return config.MockConfigForTest(t, func(in *config.Loader) {
		in.App.LogLevel = "invalid"
		in.Observability.TracesExporter = "none"
		in.Observability.MetricsExporter = "none"
		in.Observability.LogsExporter = "none"
	})
}

func freePort(t *testing.T) int {
	t.Helper()

	lc := &net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.NoError(t, ln.Close())

	return addr.Port
}
