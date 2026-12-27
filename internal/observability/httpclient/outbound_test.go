package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/observability"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// capturingRoundTripper は、委譲されたリクエストを記録するだけの RoundTripper です。
type capturingRoundTripper struct {
	got *http.Request
}

func (rt *capturingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.got = req
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestNewOutboundHTTPClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先の方針を積む transport を持つクライアントを返す", func(t *testing.T) {
			t.Parallel()

			got := NewOutboundHTTPClient(NewHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator()), true)

			require.NotNil(t, got)
			require.NotNil(t, got.Client)
			assert.IsType(t, policyStampingRoundTripper{}, got.Transport)
		})

		t.Run("リダイレクト方針を持つ", func(t *testing.T) {
			t.Parallel()

			got := NewOutboundHTTPClient(NewHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator()), false)

			require.NotNil(t, got.CheckRedirect)
			// 追従範囲そのものは Test_limitedRedirectForOutbound が持つ。ここは方針の結線だけを見る。
			assert.Equal(t, http.ErrUseLastResponse, got.CheckRedirect(&http.Request{}, nil))
		})
	})
}

func TestNewDisabledOutboundHTTPClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先の方針を積む transport を持つ", func(t *testing.T) {
			t.Parallel()

			got := NewDisabledOutboundHTTPClient(true)

			require.NotNil(t, got)
			assert.IsType(t, policyStampingRoundTripper{}, got.Transport)
		})

		t.Run("private 網宛てを許可する設定ではローカルの HTTP サーバーへ到達できる", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			resp, err := NewDisabledOutboundHTTPClient(true).Do(req)

			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("private 網宛てを許可しない設定ではローカルの HTTP サーバーへ到達できない", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			_, err = NewDisabledOutboundHTTPClient(false).Do(req)

			require.ErrorIs(t, err, errSSRFPrivateAddress)
		})
	})
}

func TestOutboundHTTPClientSharedTransport(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可する client と transport を共有しても、許可しない client は呼び出し元の ctx によらず拒否する", func(t *testing.T) {
			t.Parallel()

			srv := newPoolServer(t)
			srv.Start()
			shared := NewGuardedHTTPClientTransport(t)
			req, err := http.NewRequestWithContext(
				ContextWithAllowPrivateNetwork(context.Background(), true), http.MethodGet, srv.URL, nil,
			)
			require.NoError(t, err)
			resp, err := NewOutboundHTTPClient(shared, true).Do(req)
			require.NoError(t, err)
			drain(t, resp)

			_, err = NewOutboundHTTPClient(shared, false).Do(req)

			require.ErrorIs(t, err, errSSRFPrivateAddress)
			assert.Equal(t, int32(1), srv.hits.Load())
		})
	})
}

func Test_policyStampingRoundTripper_RoundTrip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("方針を ctx へ積んで内側へ委譲する", func(t *testing.T) {
			t.Parallel()

			for _, allowed := range []bool{true, false} {
				inner := &capturingRoundTripper{}
				rt := policyStampingRoundTripper{inner: inner, allowPrivateNetwork: allowed}
				req, err := http.NewRequestWithContext(
					context.Background(), http.MethodGet, "http://example.com", nil,
				)
				require.NoError(t, err)

				_, err = rt.RoundTrip(req)

				require.NoError(t, err)
				got, ok := inner.got.Context().Value(allowPrivateNetworkKey{}).(bool)
				require.True(t, ok, "allowPrivateNetwork が ctx に積まれていない")
				assert.Equal(t, allowed, got)
			}
		})

		t.Run("呼び出し元の Request を変更しない", func(t *testing.T) {
			t.Parallel()

			inner := &capturingRoundTripper{}
			rt := policyStampingRoundTripper{inner: inner, allowPrivateNetwork: true}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com", nil)
			require.NoError(t, err)

			_, err = rt.RoundTrip(req)

			require.NoError(t, err)
			assert.Nil(t, req.Context().Value(allowPrivateNetworkKey{}))
		})
	})
}

func Test_limitedRedirectForOutbound(t *testing.T) {
	t.Parallel()

	// redirectTo は、resp を受けて next へ向かう CheckRedirect の入力を組み立てます。
	redirectTo := func(t *testing.T, status, hops int) (*http.Request, []*http.Request) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/next", nil)
		require.NoError(t, err)
		req.Response = &http.Response{StatusCode: status}

		via := make([]*http.Request, hops)
		for i := range via {
			via[i] = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.com/start", nil)
		}

		return req, via
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メソッドと本文を保つ 307 / 308 は追従する", func(t *testing.T) {
			t.Parallel()

			for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
				req, via := redirectTo(t, status, 1)
				assert.NoErrorf(t, limitedRedirectForOutbound(req, via), "status %d で追従していない", status)
			}
		})

		t.Run("メソッドが変わりうる 301 / 302 / 303 は追従しない", func(t *testing.T) {
			t.Parallel()

			for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther} {
				req, via := redirectTo(t, status, 1)
				assert.Equalf(t, http.ErrUseLastResponse, limitedRedirectForOutbound(req, via),
					"status %d で追従している", status)
			}
		})

		t.Run("9 回目の 307 は追従し、10 回目は止める", func(t *testing.T) {
			t.Parallel()

			req, via := redirectTo(t, http.StatusTemporaryRedirect, 9)
			require.NoError(t, limitedRedirectForOutbound(req, via))

			req, via = redirectTo(t, http.StatusTemporaryRedirect, 10)
			assert.Equal(t, http.ErrUseLastResponse, limitedRedirectForOutbound(req, via))
		})

		t.Run("元レスポンスが無ければ追従しない", func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com", nil)
			require.NoError(t, err)

			assert.Equal(t, http.ErrUseLastResponse, limitedRedirectForOutbound(req, nil))
		})

		t.Run("別のホストへの転送では、対象のヘッダだけを外す", func(t *testing.T) {
			t.Parallel()

			req, via := redirectTo(t, http.StatusTemporaryRedirect, 1)
			via[0].URL.Host = "origin.example.com"
			setRedirectHeaders(req)

			require.NoError(t, limitedRedirectForOutbound(req, via))

			assert.Equal(t, http.Header{controlHeader: {controlHeader}}, req.Header)
		})

		t.Run("同じホストへの転送では、ヘッダを外さない", func(t *testing.T) {
			t.Parallel()

			req, via := redirectTo(t, http.StatusPermanentRedirect, 1)
			setRedirectHeaders(req)
			want := req.Header.Clone()

			require.NoError(t, limitedRedirectForOutbound(req, via))

			assert.Equal(t, want, req.Header)
		})
	})
}

func Test_redirectLeftOriginalHost(t *testing.T) {
	t.Parallel()

	const (
		origin = "http://a.example.com/start"
		other  = "http://b.example.com/next"
	)
	to := func(url string) *http.Request {
		return httptest.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初のホストに留まる間は false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, redirectLeftOriginalHost(to(origin), nil))
			assert.False(t, redirectLeftOriginalHost(to(origin), []*http.Request{to(origin)}))
			assert.False(t, redirectLeftOriginalHost(to(origin), []*http.Request{to(origin), to(origin)}))
		})

		t.Run("別のホストへ向かうときは true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, redirectLeftOriginalHost(to(other), []*http.Request{to(origin)}))
		})

		t.Run("ポートだけが違っても別のホストとみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, redirectLeftOriginalHost(to("http://a.example.com:8080/next"), []*http.Request{to(origin)}))
		})

		t.Run("一度離れた後は、元のホストへ戻っても true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, redirectLeftOriginalHost(to(origin), []*http.Request{to(origin), to(other)}))
		})
	})
}
