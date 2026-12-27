package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewNoopHTTPClientTransport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SSRFガードを無効化し loopback 宛ての実接続を許可する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			transport := NewNoopHTTPClientTransport(t)
			require.NotNil(t, transport)

			// permissive な dial control により loopback(httptest) 宛ての実 dial が拒否されず接続できる。
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			resp, err := (&http.Client{Transport: transport.RoundTripper()}).Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		})
	})
}

func TestNewGuardedHTTPClientTransport(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SSRFガードを残し方針未指定の loopback 宛てを拒否する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			transport := NewGuardedHTTPClientTransport(t)
			require.NotNil(t, transport)

			// permissive でない dial control のため、許可を積んでいない loopback 宛ては dial で落ちる。
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			_, err = (&http.Client{Transport: transport.RoundTripper()}).Do(req)

			require.ErrorIs(t, err, errSSRFPrivateAddress)
		})
	})
}

func Test_permissiveDialControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SSRFガードが拒否する宛先も含めて全て許可する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			// guardedDialControl が拒否する宛先（loopback / link-local / 予約帯）でも nil を返す。
			require.NoError(t, permissiveDialControl(ctx, "tcp", "127.0.0.1:8080", nil))
			require.NoError(t, permissiveDialControl(ctx, "tcp", "169.254.169.254:80", nil))
			require.NoError(t, permissiveDialControl(ctx, "tcp", "192.0.2.1:80", nil))
			// パース不能なアドレスでも fail-close しない（テスト用の素通し）。
			require.NoError(t, permissiveDialControl(ctx, "tcp", "noport", nil))
		})
	})
}
