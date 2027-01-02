package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func requireStatus(t *testing.T, want int, handler http.Handler, target string) {
	t.Helper()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))

	require.Equal(t, want, rec.Code)
}

func requirePattern(t *testing.T, want, target string) {
	t.Helper()

	_, pattern := pprofMux().Handler(httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))

	require.Equal(t, want, pattern)
}

func getStatus(t *testing.T, addr, path string) int {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	return res.StatusCode
}

func handleOnDefaultMux(t *testing.T) string {
	t.Helper()

	id, err := uuid.New()
	require.NoError(t, err)
	path := "/__metrics_default_mux__/" + id.String()
	http.HandleFunc(path, func(http.ResponseWriter, *http.Request) {})
	requireStatus(t, http.StatusOK, http.DefaultServeMux, path)

	return path
}

func Test_metricsServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Addrとハンドラと全タイムアウトが宣言通りに設定される", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			mtcCfg := config.NewMetricsConfig(cfg)

			srv := metricsServer(mtcCfg)
			require.NotNil(t, srv)
			assert.Equal(t, mtcCfg.Host()+":"+strconv.Itoa(mtcCfg.Port()), srv.Addr)
			assert.Equal(t, readHeaderTimeout, srv.ReadHeaderTimeout)
			assert.Equal(t, readTimeout, srv.ReadTimeout)
			assert.Equal(t, writeTimeout, srv.WriteTimeout)
			assert.Equal(t, idleTimeout, srv.IdleTimeout)
		})

		t.Run("pprof が答える", func(t *testing.T) {
			t.Parallel()
			requireStatus(t, http.StatusOK, metricsServer(config.NewMetricsConfig(config.MockConfigForTest(t))).Handler, "/debug/pprof/")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定の mux に足した口は見えない", func(t *testing.T) {
			t.Parallel()

			path := handleOnDefaultMux(t)

			requireStatus(t, http.StatusNotFound, metricsServer(config.NewMetricsConfig(config.MockConfigForTest(t))).Handler, path)
		})
	})
}

func Test_pprofMux(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧が答える", func(t *testing.T) {
			t.Parallel()
			requireStatus(t, http.StatusOK, pprofMux(), "/debug/pprof/")
		})

		t.Run("名前付きのプロファイルが答える", func(t *testing.T) {
			t.Parallel()
			requireStatus(t, http.StatusOK, pprofMux(), "/debug/pprof/heap")
		})

		t.Run("cmdline が答える", func(t *testing.T) {
			t.Parallel()
			requireStatus(t, http.StatusOK, pprofMux(), "/debug/pprof/cmdline")
		})

		t.Run("profile が登録されている", func(t *testing.T) {
			t.Parallel()
			requirePattern(t, "GET /debug/pprof/profile", "/debug/pprof/profile")
		})

		t.Run("symbol が答える", func(t *testing.T) {
			t.Parallel()
			requireStatus(t, http.StatusOK, pprofMux(), "/debug/pprof/symbol")
		})

		t.Run("trace が登録されている", func(t *testing.T) {
			t.Parallel()
			requirePattern(t, "GET /debug/pprof/trace", "/debug/pprof/trace")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("POST は断る", func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			pprofMux().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/debug/pprof/symbol", nil))

			require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		})
	})
}

func Test_logListenError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilは何もログしない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			logger := mock_logging.NewMockLogger(ctrl)

			logListenError(logger, nil)
		})

		t.Run("ErrServerClosedは正常停止としてログしない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			logger := mock_logging.NewMockLogger(ctrl)

			logListenError(logger, http.ErrServerClosed)
		})

		t.Run("それ以外のエラーはErrorで1回ログする", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			logger := mock_logging.NewMockLogger(ctrl)
			logger.EXPECT().Named("metrics.ListenAndServe").Return(logger)
			logger.EXPECT().Error(gomock.Any(), "metrics server error", gomock.Any())

			logListenError(logger, xerrors.New("bind failed"))
		})
	})
}

func TestNewMetricsServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動から停止までのライフサイクルがpanicせず完了する", func(t *testing.T) {
			t.Parallel()

			// 固定ポートの bind 衝突を避けるため、エフェメラルポート(:0)で待ち受けさせる。
			cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Metrics.Port = 0 })
			mtcCfg := config.NewMetricsConfig(cfg)

			start, end := NewMetricsServer(mtcCfg, logging.NewTestLogger(t))
			require.NotNil(t, start)
			require.NotNil(t, end)

			assert.NotPanics(t, func() {
				start()
				end(context.Background())
			})
		})

		t.Run("起動すると pprof だけに答え、停止すると待ち受けを閉じる", func(t *testing.T) {
			t.Parallel()

			host := config.NewMetricsConfig(config.MockConfigForTest(t)).Host()
			port := reservePort(t, host)
			addr := net.JoinHostPort(host, strconv.Itoa(port))
			mtcCfg := config.NewMetricsConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Metrics.Port = port }))

			onDefaultMux := handleOnDefaultMux(t)
			start, end := NewMetricsServer(mtcCfg, logging.NewTestLogger(t))
			t.Cleanup(func() { end(context.Background()) })
			start()
			requireListening(t, addr)

			assert.Equal(t, http.StatusOK, getStatus(t, addr, "/debug/pprof/"))
			assert.Equal(t, http.StatusNotFound, getStatus(t, addr, onDefaultMux))

			end(t.Context())

			_, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(t.Context(), "tcp", addr)
			require.Error(t, err)
		})

		t.Run("起動していないサーバーへの停止でもpanicしない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			mtcCfg := config.NewMetricsConfig(cfg)

			_, end := NewMetricsServer(mtcCfg, logging.NewTestLogger(t))

			assert.NotPanics(t, func() { end(context.Background()) })
		})
	})
}

func Test_startAndStop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("処理中のリクエストを待たずに接続を閉じ、本体の停止に猶予を残す", func(t *testing.T) {
			t.Parallel()

			entered := make(chan struct{}, 1)
			release := make(chan struct{})

			port := reservePort(t, config.NewMetricsConfig(config.MockConfigForTest(t)).Host())
			mtcCfg := config.NewMetricsConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Metrics.Port = port }))

			srv := metricsServer(mtcCfg)
			srv.Handler = blockingHandler(entered, release)

			start, stopMetrics := startAndStop(srv, logging.NewTestLogger(t))
			start()
			t.Cleanup(func() { stopMetrics(context.Background()) })
			// 停止がハンドラを待つ実装に戻っても後始末が止まらないよう、停止より先に解放する。
			t.Cleanup(func() { close(release) })

			addr := net.JoinHostPort(mtcCfg.Host(), strconv.Itoa(port))
			clientErr := requestInFlight(t, addr, entered)

			ctx, signal := context.WithCancel(t.Context())
			stopped := false
			err := RunServer(ctx, stopgrace.New(5*time.Second), AppFuncs{
				Start: func(context.Context) error { signal(); return nil },
				Stop: func(ctx context.Context) error {
					stopped = true

					return ctx.Err()
				},
				StopMetrics: stopMetrics,
			})

			require.NoError(t, err)
			assert.True(t, stopped, "ハンドラが戻る前に、本体の停止が始まる")

			select {
			case err := <-clientErr:
				require.Error(t, err, "処理中の接続は切れる")
			case <-time.After(5 * time.Second):
				t.Fatal("接続が閉じられなかった")
			}
		})
	})
}

func Test_logCloseError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilエラーはログしない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			logCloseError(t.Context(), logger, nil)

			assert.Zero(t, observed.Len())
		})

		t.Run("失敗は1回ログする", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			logCloseError(t.Context(), logger, xerrors.New("close failed"))

			assert.Equal(t, 1, observed.FilterMessage("metrics server close error").Len())
		})
	})
}

// blockingHandler は、最初の呼び出しで entered を通知し release まで待機するハンドラを返します。
func blockingHandler(entered chan<- struct{}, release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}
}

// reservePort は、host と同じ family で bind 可能なポートを予約し確定ポートを返します。
func reservePort(t *testing.T, host string) int {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", host+":0")
	require.NoError(t, err)
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	return port
}

func requireListening(t *testing.T, addr string) {
	t.Helper()

	require.Eventually(t, func() bool {
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
		if err != nil {
			return false
		}

		return conn.Close() == nil
	}, 10*time.Second, 5*time.Millisecond)
}

// requestInFlight は、addr の待ち受けを待ってからリクエストを送り、ハンドラへの進入を待ちます。
// 戻り値は、そのリクエストの結果を 1 回だけ受け取る channel です。
func requestInFlight(t *testing.T, addr string, entered <-chan struct{}) <-chan error {
	t.Helper()

	requireListening(t, addr)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr, nil)
	require.NoError(t, err)

	result := make(chan error, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			_, err = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
		}
		result <- err
	}()

	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("進行中ハンドラへ到達しなかった")
	}

	return result
}
