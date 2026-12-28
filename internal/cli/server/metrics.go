package server

import (
	"context"
	"net/http"
	"net/http/pprof"
	"strconv"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 60 * time.Second
)

// metricsServer は、pprof を公開する補助 HTTP サーバーを生成します。
func metricsServer(mtcCfg config.MetricsConfig) *http.Server {
	return &http.Server{
		Addr:              mtcCfg.Host() + ":" + strconv.Itoa(mtcCfg.Port()),
		Handler:           pprofMux(),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// pprofMux は、pprof だけに答える mux を返します。既定の mux に登録された口は公開しません。
func pprofMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	return mux
}

// NewMetricsServer は、メトリクスサーバーの開始および終了関数を生成します。
// 終了関数は処理中のリクエストを待たずに接続を閉じます。待つと、その分だけ本体の停止の猶予が減ります。
func NewMetricsServer(mtcCfg config.MetricsConfig, logger logging.Logger) (func(), func(ctx context.Context)) {
	return startAndStop(metricsServer(mtcCfg), logger)
}

func startAndStop(srv *http.Server, logger logging.Logger) (func(), func(ctx context.Context)) {
	start := func() {
		go func() {
			logListenError(logger, srv.ListenAndServe())
		}()
	}
	end := func(ctx context.Context) {
		logCloseError(ctx, logger, srv.Close())
	}
	return start, end
}

// logCloseError は、補助サーバーの Close の失敗をログに記録します。
func logCloseError(ctx context.Context, logger logging.Logger, err error) {
	if err != nil {
		logger.Named("metrics.Close").Error(ctx, "metrics server close error", logging.Error(logging.ErrorKey, err))
	}
}

// logListenError は、補助サーバーの ListenAndServe 戻り値を判定し、正常停止(ErrServerClosed)以外の
// エラーのみをログ記録します。bind 失敗等でアプリ本体を巻き込まないよう、panic せずログに留めます。
func logListenError(logger logging.Logger, err error) {
	if err != nil && !xerrors.Is(err, http.ErrServerClosed) {
		logger.Named("metrics.ListenAndServe").Error(context.Background(), "metrics server error", logging.Error(logging.ErrorKey, err))
	}
}
