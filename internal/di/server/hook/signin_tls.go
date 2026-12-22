package hook

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/server"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
)

// NewSignInTLS は、サインイン専用の TLS リスナーを提供します。鍵を読めない場合やポートを確保できない場合は起動に失敗します。
func NewSignInTLS(e *echo.Echo, cfg *config.LocalSignInConfig, srvCfg *config.ServerConfig, log logging.Logger) Provisioner {
	srv := server.NewHTTPServer(e, srvCfg)
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !server.IsSignInPath(r.URL.EscapedPath()) {
			http.NotFound(w, r)
			return
		}
		e.ServeHTTP(w, r)
	})
	srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}

	return Provisioner{
		Name: "local-sign-in-tls",
		Provision: func(ctx context.Context) error {
			cert, err := tls.LoadX509KeyPair(cfg.TLSCertificate(), cfg.TLSKey())
			if err != nil {
				return xerrors.Wrap(err, "invalid local sign-in TLS certificate or key")
			}
			srv.TLSConfig.Certificates = []tls.Certificate{cert}
			ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddress())
			if err != nil {
				return xerrors.Wrap(err, "failed to listen for local sign-in")
			}
			go func() {
				if err := srv.ServeTLS(ln, "", ""); err != nil && !xerrors.Is(err, http.ErrServerClosed) {
					log.Error(context.WithoutCancel(ctx), "local sign-in TLS stopped", logging.Error(logging.ErrorKey, err))
				}
			}()
			return nil
		},
		Teardown: srv.Shutdown,
	}
}
