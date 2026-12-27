package worker

import (
	"context"
	"net"
	"net/http"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

const (
	healthReadHeaderTimeout = 5 * time.Second
	healthReadTimeout       = 10 * time.Second
	healthWriteTimeout      = 10 * time.Second
	healthIdleTimeout       = 60 * time.Second
)

// NewHealthServer は、liveness(/healthz) と readiness(/readyz) を公開する health listener の
// 開始・終了関数を返します。ready は readiness 判定（例: engine.Healthy）を渡します。
// 開始関数は addr を確保してから戻り、確保できなければエラーを返します。
// metrics サーバーと異なり専用の ServeMux を使い、pprof/metrics と衝突しません。
func NewHealthServer(addr string, ready func() bool, logger logging.Logger) (func(context.Context) error, func(context.Context)) {
	srv := &http.Server{
		Handler:           healthMux(ready),
		ReadHeaderTimeout: healthReadHeaderTimeout,
		ReadTimeout:       healthReadTimeout,
		WriteTimeout:      healthWriteTimeout,
		IdleTimeout:       healthIdleTimeout,
	}

	var ln net.Listener

	start := func(ctx context.Context) error {
		var err error
		if ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", addr); err != nil {
			return xerrors.Wrap(err, "failed to listen on worker health address "+addr)
		}
		go func() {
			if err := srv.Serve(ln); err != nil && !xerrors.Is(err, http.ErrServerClosed) {
				logger.Named("worker.health").Error(ctx, "health server error", logging.Error(logging.ErrorKey, err))
			}
		}()
		return nil
	}
	stop := func(ctx context.Context) {
		if err := srv.Shutdown(ctx); err != nil {
			logger.Named("worker.health").Error(ctx, "health server shutdown error", logging.Error(logging.ErrorKey, err))
		}
		// Shutdown は、Serve がまだ登録していない listener を閉じない。
		if ln != nil {
			_ = ln.Close()
		}
	}
	return start, stop
}

// healthMux は、liveness(/healthz) と readiness(/readyz) を提供する ServeMux を構築します。
func healthMux(ready func() bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if ready() {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ready"))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("not ready"))
	})
	return mux
}
