package httpclient

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requestTimeout は、壊れた実装で試験が待ち続けないための上限です。
const requestTimeout = 10 * time.Second

// poolServer は、届いた要求と張られた接続の数を数える loopback のサーバーです。
type poolServer struct {
	*httptest.Server

	hits  atomic.Int32
	conns atomic.Int32
	block chan struct{}
}

// newPoolServer は、停止した poolServer を返します。block を閉じるまで /block への要求は応答を終えません。
func newPoolServer(t *testing.T) *poolServer {
	t.Helper()

	s := &poolServer{block: make(chan struct{})}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		_, _ = io.WriteString(w, "body")
		if r.URL.Path == "/block" {
			if err := http.NewResponseController(w).Flush(); err != nil {
				return
			}
			select {
			case <-s.block:
			case <-r.Context().Done():
			}
		}
	}))
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			s.conns.Add(1)
		}
	}
	t.Cleanup(s.Close)

	return s
}

// startHTTP2 は、サーバーを HTTP/2 で起動し、rt の 2 つのプールにその証明書を信頼させます。
func (s *poolServer) startHTTP2(t *testing.T, rt guardedTransport) {
	t.Helper()

	s.EnableHTTP2 = true
	s.StartTLS()
	trusted, ok := s.Client().Transport.(*http.Transport)
	require.True(t, ok)
	for _, pool := range []http.RoundTripper{rt.allowed, rt.denied} {
		tr, ok := pool.(*http.Transport)
		require.True(t, ok)
		tr.TLSClientConfig = trusted.TLSClientConfig.Clone()
	}
}

// open は、許可を積んで url へ GET し、本文を読む前の応答を返します。
func open(t *testing.T, rt http.RoundTripper, url string, allowPrivateNetwork bool) (*http.Response, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ContextWithAllowPrivateNetwork(ctx, allowPrivateNetwork), http.MethodGet, url, nil)
	require.NoError(t, err)

	return (&http.Client{Transport: rt}).Do(req)
}

// drain は、応答の本文を読み切って閉じ、接続をプールへ戻します。
func drain(t *testing.T, resp *http.Response) {
	t.Helper()

	_, err := io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
}

func Test_newGuardedTransport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可ごとに別の transport を作り、それぞれの許可を dial control へ渡す", func(t *testing.T) {
			t.Parallel()

			var given []bool
			rt := newGuardedTransport(func(allowPrivateNetwork bool) dialControl {
				given = append(given, allowPrivateNetwork)
				return guardedDialControl(allowPrivateNetwork)
			})

			assert.Equal(t, []bool{true, false}, given)
			assert.NotSame(t, rt.allowed, rt.denied)
		})
	})
}

func Test_guardedTransport_RoundTrip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可を積んだ要求は許可ありのプールへ渡す", func(t *testing.T) {
			t.Parallel()

			allowed, denied := &capturingRoundTripper{}, &capturingRoundTripper{}

			resp, err := open(t, guardedTransport{allowed: allowed, denied: denied}, "http://example.com", true)

			require.NoError(t, err)
			drain(t, resp)
			assert.NotNil(t, allowed.got)
			assert.Nil(t, denied.got)
		})

		t.Run("拒否を積んだ要求は許可なしのプールへ渡す", func(t *testing.T) {
			t.Parallel()

			allowed, denied := &capturingRoundTripper{}, &capturingRoundTripper{}

			resp, err := open(t, guardedTransport{allowed: allowed, denied: denied}, "http://example.com", false)

			require.NoError(t, err)
			drain(t, resp)
			assert.Nil(t, allowed.got)
			assert.NotNil(t, denied.got)
		})

		t.Run("許可を積んでいない要求は許可なしのプールへ渡す", func(t *testing.T) {
			t.Parallel()

			allowed, denied := &capturingRoundTripper{}, &capturingRoundTripper{}
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com", nil)

			resp, err := guardedTransport{allowed: allowed, denied: denied}.RoundTrip(req)

			require.NoError(t, err)
			drain(t, resp)
			assert.Nil(t, allowed.got)
			assert.NotNil(t, denied.got)
		})

		t.Run("許可が同じ要求は接続を使い回し、違う要求とは共有しない", func(t *testing.T) {
			t.Parallel()

			srv := newPoolServer(t)
			srv.Start()
			rt := newGuardedTransport(permissiveDialControl)

			for _, allowPrivateNetwork := range []bool{false, true, false, true} {
				resp, err := open(t, rt, srv.URL, allowPrivateNetwork)
				require.NoError(t, err)
				drain(t, resp)
			}

			assert.Equal(t, int32(4), srv.hits.Load())
			assert.Equal(t, int32(2), srv.conns.Load())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTP/1.1 で、許可のある要求が張った接続があっても、許可の無い要求は拒否する", func(t *testing.T) {
			t.Parallel()

			srv := newPoolServer(t)
			srv.Start()
			rt := newGuardedTransport(guardedDialControl)
			resp, err := open(t, rt, srv.URL, true)
			require.NoError(t, err)
			require.Equal(t, 1, resp.ProtoMajor)
			drain(t, resp)

			_, err = open(t, rt, srv.URL, false)

			require.ErrorIs(t, err, errSSRFPrivateAddress)
			assert.Equal(t, int32(1), srv.hits.Load())
		})

		t.Run("HTTP/2 で、許可のある要求が処理中でも、許可の無い要求はその接続に相乗りしない", func(t *testing.T) {
			t.Parallel()

			srv := newPoolServer(t)
			rt := newGuardedTransport(guardedDialControl)
			srv.startHTTP2(t, rt)
			release := sync.OnceFunc(func() { close(srv.block) })
			t.Cleanup(release)
			inFlight, err := open(t, rt, srv.URL+"/block", true)
			require.NoError(t, err)
			require.Equal(t, 2, inFlight.ProtoMajor)

			_, err = open(t, rt, srv.URL, false)
			release()
			drain(t, inFlight)

			require.ErrorIs(t, err, errSSRFPrivateAddress)
			assert.Equal(t, int32(1), srv.hits.Load())
		})
	})
}
