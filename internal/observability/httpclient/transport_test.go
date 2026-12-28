package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// errTestDialBlocked は、注入した dial control が接続を拒否したことを示すテスト用センチネルです。
var errTestDialBlocked = xerrors.New("dial blocked by test control")

func TestNewHTTPClientTransport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成したRoundTripperでリクエストを送信できる", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)

			transport := NewHTTPClientTransport(
				noop.NewTracerProvider(), observability.NewTextMapPropagator(),
			)
			require.NotNil(t, transport)

			// httptest は loopback のため、SSRF ガードを通すには private 許可フラグが要る。
			ctx := ContextWithAllowPrivateNetwork(context.Background(), true)
			client := &http.Client{Transport: transport.RoundTripper()}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			resp, err := client.Do(req)
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })
			assert.Equal(t, http.StatusOK, resp.StatusCode)
		})
	})
}

func TestHTTPClientTransport_RoundTripper(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("span用URL redactionを最外層に持つRoundTripperを返す", func(t *testing.T) {
			t.Parallel()

			transport := newHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator(), permissiveDialControl)

			redacting, ok := transport.RoundTripper().(spanURLRedactingRoundTripper)
			require.True(t, ok)
			assert.NotNil(t, redacting.inner)
		})
	})
}

func Test_newHTTPClientTransport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注入したdial controlを経由して宛先へ接続する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			var gotAddr string
			transport := newHTTPClientTransport(
				noop.NewTracerProvider(),
				observability.NewTextMapPropagator(),
				func(bool) dialControl {
					return func(_ context.Context, _, address string, _ syscall.RawConn) error {
						gotAddr = address
						return nil
					}
				},
			)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			resp, err := (&http.Client{Transport: transport.RoundTripper()}).Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			// 既定の guardedDialControl ではなく注入した control が dial 判定に使われている。
			assert.Equal(t, srv.Listener.Addr().String(), gotAddr)
		})

		t.Run("応答の本文を読み切らずに閉じると、接続も閉じる", func(t *testing.T) {
			t.Parallel()

			disconnected := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				<-r.Context().Done()
				close(disconnected)
			}))
			t.Cleanup(srv.Close)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			resp, err := (&http.Client{Transport: NewNoopHTTPClientTransport(t).RoundTripper()}).Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			select {
			case <-disconnected:
			case <-time.After(requestTimeout):
				assert.Fail(t, "本文を閉じても接続が残っている")
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dial controlが拒否した宛先へは接続せずエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			control := func(context.Context, string, string, syscall.RawConn) error { return errTestDialBlocked }

			transport := newHTTPClientTransport(
				noop.NewTracerProvider(),
				observability.NewTextMapPropagator(),
				func(bool) dialControl { return control },
			)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			resp, err := (&http.Client{Transport: transport.RoundTripper()}).Do(req)
			require.ErrorIs(t, err, errTestDialBlocked)
			assert.Nil(t, resp)
		})
	})
}
