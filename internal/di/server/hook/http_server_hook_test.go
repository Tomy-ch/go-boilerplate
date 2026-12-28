package hook

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/server"
	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	"go-boilerplate/internal/di/server/extension"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// namedFunc は、関数の完全名から、クロージャの番号を除いた最も内側の関数名を取り出します。
var namedFunc = regexp.MustCompile(`(\w+)(?:\.func\d+)*$`)

func TestRegisterHTTPServerHooks(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)

	var startFn func(context.Context) error
	var shutdownFn func(context.Context) error
	dummy := func(context.Context) error { return nil }

	mockReg := mock_lifecycle.NewMockRegistrar(ctrl)
	mockReg.EXPECT().RegisterStart(gomock.AssignableToTypeOf(dummy)).Do(func(args ...any) {
		fn, ok := args[0].(func(context.Context) error)
		require.True(t, ok)
		startFn = fn
	}).Times(1)

	mockLogger := mock_logging.NewMockLogger(ctrl)
	mockReg.EXPECT().RegisterStop(gomock.AssignableToTypeOf(dummy)).Do(func(args ...any) {
		fn, ok := args[0].(func(context.Context) error)
		require.True(t, ok)
		shutdownFn = fn
	}).Times(1)

	cfg := config.MockConfigForTest(t)
	appCfg := config.NewApplicationConfig(cfg)
	secCfg := config.NewSecurityConfig(cfg)
	srvCfg := config.NewServerConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)

	_, srv := newTestHTTPServer(t, srvCfg)

	mockLogger.EXPECT().Named(serveLifecycleLoggerName).Return(mockLogger)
	// 登録された stop を駆動すると HTTP shutdown まで進む。その経路のログは別テストが見る。
	mockLogger.EXPECT().Named("server.Stop").Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	drained := false
	grace := &fakeGrace{calls: &callLog{}}
	RegisterHTTPServerHooks(HTTPServerHooksIn{
		Srv: srv, Reg: mockReg, Log: mockLogger, AppCfg: appCfg, SecCfg: secCfg, SrvCfg: srvCfg, OSCfg: osCfg,
		Applied: &extension.AppliedServerExtends{},
		Grace:   grace,
		Startup: []StartupProbe{{Name: "store", Probe: func(context.Context) error { return errParticipant }}},
		Drainers: []Drainer{{Name: "sse", Drain: func(context.Context) error {
			drained = true

			return nil
		}}},
	})
	require.NotNil(t, startFn)
	require.NotNil(t, shutdownFn)

	// 登録されたのが参加者を含む serveLifecycle の start / stop であることを、到達確認の失敗と drain の実行で確かめる。
	require.ErrorIs(t, startFn(t.Context()), errParticipant)
	require.NoError(t, shutdownFn(t.Context()))
	assert.True(t, drained)
	require.Len(t, grace.notified, 1, "渡した通知先が起動の失敗を受け取る")
	require.ErrorIs(t, grace.notified[0], errParticipant)
}

func Test_newStartServerFunc(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTPサーバーが起動し設定ポートで待ち受けること", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)

			mockLogger := mock_logging.NewMockLogger(ctrl)
			namedMock := mock_logging.NewMockLogger(ctrl)

			mockLogger.EXPECT().Named("server.Start").Return(namedMock).AnyTimes()
			namedMock.EXPECT().
				Info(gomock.Any(), "http started", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Times(1)
			namedMock.EXPECT().Error(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

			port := freePort(t)

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = port })
			appCfg := config.NewApplicationConfig(cfg)
			secCfg := config.NewSecurityConfig(cfg)
			srvCfg := config.NewServerConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			e, srv := newTestHTTPServer(t, srvCfg)
			e.GET("/ping", func(c *echo.Context) error { return c.NoContent(http.StatusNoContent) })

			fn := newStartServerFunc(srv, mockLogger, appCfg, secCfg, srvCfg, osCfg)
			require.NoError(t, fn(context.Background()))

			t.Cleanup(func() {
				_ = srv.Shutdown(context.Background())
			})

			// TCP の接続確立はリッスンだけで成立するため、実際にリクエストを処理できることまで確かめる。
			url := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/ping"
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
			require.NoError(t, err)
			resp, err := (&http.Client{Timeout: time.Second}).Do(req)
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポートのリッスンに失敗した場合、エラーが返されること", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)

			mockLogger := mock_logging.NewMockLogger(ctrl)

			lc := &net.ListenConfig{}
			ln, err := lc.Listen(context.Background(), "tcp", ":0")
			require.NoError(t, err)
			tcpAddr, ok := ln.Addr().(*net.TCPAddr)
			require.True(t, ok)
			port := tcpAddr.Port
			t.Cleanup(func() {
				_ = ln.Close()
			})

			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = port })
			appCfg := config.NewApplicationConfig(cfg)
			secCfg := config.NewSecurityConfig(cfg)
			srvCfg := config.NewServerConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			_, srv := newTestHTTPServer(t, srvCfg)
			fn := newStartServerFunc(srv, mockLogger, appCfg, secCfg, srvCfg, osCfg)

			err = fn(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to listen on port")
		})

		t.Run("context が終わっていれば、待ち受けを閉じてその理由を返すこと", func(t *testing.T) {
			t.Parallel()

			port := freePort(t)
			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = port })
			srvCfg := config.NewServerConfig(cfg)
			_, srv := newTestHTTPServer(t, srvCfg)
			fn := newStartServerFunc(
				srv, mock_logging.NewMockLogger(gomock.NewController(t)), config.NewApplicationConfig(cfg),
				config.NewSecurityConfig(cfg), srvCfg, config.NewOperatingSystemConfig(cfg),
			)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.ErrorIs(t, fn(ctx), context.Canceled)

			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":"+strconv.Itoa(port))
			require.NoError(t, err)
			require.NoError(t, ln.Close())
		})
	})
}

func Test_serveHTTP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Shutdownによる停止ではErrorログを出さない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockLogger := mock_logging.NewMockLogger(ctrl)

			cfg := config.MockConfigForTest(t)
			srvCfg := config.NewServerConfig(cfg)
			_, srv := newTestHTTPServer(t, srvCfg)

			lc := &net.ListenConfig{}
			ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)

			done := make(chan struct{})
			go func() {
				serveHTTP(context.Background(), srv, ln, mockLogger)
				close(done)
			}()

			require.NoError(t, srv.Shutdown(context.Background()))
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("serveHTTP が終了しなかった")
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("http.ErrServerClosed以外で終了するとErrorログを出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockLogger := mock_logging.NewMockLogger(ctrl)
			namedMock := mock_logging.NewMockLogger(ctrl)

			mockLogger.EXPECT().Named("server.Start").Return(namedMock).Times(1)
			namedMock.EXPECT().
				Error(gomock.Any(), "failed to start http server", gomock.Any()).
				Times(1)

			cfg := config.MockConfigForTest(t)
			srvCfg := config.NewServerConfig(cfg)
			_, srv := newTestHTTPServer(t, srvCfg)

			lc := &net.ListenConfig{}
			ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			// 閉じた Listener を渡し、正常停止以外の終了を再現する。
			require.NoError(t, ln.Close())

			serveHTTP(context.Background(), srv, ln, mockLogger)
		})
	})
}

func Test_newStopServerFunc(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("処理中接続が無ければ即座にShutdownしInfoログを出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockLogger := mock_logging.NewMockLogger(ctrl)
			mockLogger.EXPECT().Named("server.Stop").Return(mockLogger).AnyTimes()
			mockLogger.EXPECT().Info(gomock.Any(), "http stopping", gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

			cfg := config.MockConfigForTest(t)
			srvCfg := config.NewServerConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			_, srv := newTestHTTPServer(t, srvCfg)
			fn := newStopServerFunc(srv, mockLogger, osCfg)

			require.NoError(t, fn(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("処理中接続が残りShutdownがタイムアウトするとErrorログを出しエラーを返す", func(t *testing.T) {
			t.Parallel()

			logger, emitted := newCallerLogger(t)

			cfg := config.MockConfigForTest(t)
			srvCfg := config.NewServerConfig(cfg)
			osCfg := config.NewOperatingSystemConfig(cfg)

			e, srv := newTestHTTPServer(t, srvCfg)

			// ハンドラを処理中にして接続を active に保ち、Shutdown を idle 完了させない
			entered := make(chan struct{})
			release := make(chan struct{})
			e.GET("/block", func(c *echo.Context) error {
				close(entered)
				<-release
				return c.NoContent(http.StatusOK)
			})

			lc := &net.ListenConfig{}
			ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { close(release) })

			go func() {
				req, rerr := http.NewRequestWithContext(
					context.Background(),
					http.MethodGet,
					"http://"+ln.Addr().String()+"/block",
					nil,
				)
				if rerr != nil {
					return
				}
				resp, gerr := http.DefaultClient.Do(req)
				if gerr == nil {
					_ = resp.Body.Close()
				}
			}()
			<-entered // リクエストが処理中＝接続が active になったことを保証

			// 既に期限の切れた context で Shutdown → 処理中接続が残り context error を返す
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			fn := newStopServerFunc(srv, logger, osCfg)
			require.Error(t, fn(ctx))
			assert.Equal(t, []string{
				"info server.Stop: http stopping (http_server_hook.go newStopServerFunc)",
				"error server.Stop: failed to shutdown http server (http_server_hook.go newStopServerFunc)",
			}, emitted())
		})
	})
}

func Test_lifecycleEventFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("イベント種別とタイムゾーンを引数の値で付与する", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLogger(t)
			logger.Info(context.Background(), "lifecycle event",
				lifecycleEventFields(logging.EventTypeStart, "Asia/Tokyo")...)

			require.Equal(t, 1, logs.Len())
			fields := logs.All()[0].ContextMap()
			assert.Equal(t, logging.EventTypeStart, fields[logging.EventTypeKey])
			assert.Equal(t, "Asia/Tokyo", fields[logging.EventTzKey])
		})

		t.Run("発生時刻に呼び出し時点の現在時刻を付与する", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLogger(t)

			before := time.Now()
			fields := lifecycleEventFields(logging.EventTypeEnd, "UTC")
			after := time.Now()
			logger.Info(context.Background(), "lifecycle event", fields...)

			require.Equal(t, 1, logs.Len())
			rawAt, ok := logs.All()[0].ContextMap()[logging.EventAtKey].(string)
			require.True(t, ok)

			eventAt, err := time.Parse(time.RFC3339Nano, rawAt)
			require.NoError(t, err)
			assert.False(t, eventAt.Before(before))
			assert.False(t, eventAt.After(after))
		})
	})
}

// newTestHTTPServer は、テスト用の HTTP サーバーを Echo とともに構築します。
func newTestHTTPServer(t *testing.T, srvCfg config.ServerConfig) (*echo.Echo, *http.Server) {
	t.Helper()
	e := server.NewAppServer()
	return e, server.NewHTTPServer(e, srvCfg)
}

// freePort は、OS が割り当てた空きポート番号を返します。
func freePort(t *testing.T) int {
	t.Helper()
	lc := &net.ListenConfig{}
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.NoError(t, ln.Close())
	return tcpAddr.Port
}

// newCallerLogger は、Logger と、出たログを「レベル 名前: メッセージ (ファイル 関数)」の形で出た順に返す関数を返します。
// ファイルと関数は caller が指す位置です。
func newCallerLogger(t *testing.T) (logging.Logger, func() []string) {
	t.Helper()
	logger, logs := logging.NewObservedTestLoggerWithCaller(t)

	return logger, func() []string {
		emitted := make([]string, 0, logs.Len())
		for _, e := range logs.All() {
			name := namedFunc.FindStringSubmatch(e.Caller.Function)
			require.NotNil(t, name, e.Caller.Function)
			emitted = append(emitted, fmt.Sprintf(
				"%s %s: %s (%s %s)", e.Level, e.LoggerName, e.Message, filepath.Base(e.Caller.File), name[1],
			))
		}

		return emitted
	}
}
