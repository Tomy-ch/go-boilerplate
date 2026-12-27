package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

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
			require.NotNil(t, got.client)
			assert.IsType(t, policyStampingRoundTripper{}, got.client.Transport)
		})

		t.Run("リダイレクト方針を持つ", func(t *testing.T) {
			t.Parallel()

			got := NewOutboundHTTPClient(NewHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator()), false)

			require.NotNil(t, got.client.CheckRedirect)
			// 追従範囲そのものは Test_limitedRedirectForOutbound が持つ。ここは方針の結線だけを見る。
			assert.Equal(t, http.ErrUseLastResponse, got.client.CheckRedirect(&http.Request{}, nil))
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
			assert.IsType(t, policyStampingRoundTripper{}, got.client.Transport)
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

func TestOutboundHTTPClient_Do(t *testing.T) {
	t.Parallel()

	const secrets = "?mark=querymark#fragmentmark"

	send := func(ctx context.Context, t *testing.T, client *OutboundHTTPClient, target string) *url.Error {
		t.Helper()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		if resp != nil {
			require.NoError(t, resp.Body.Close())
		}
		var urlErr *url.Error
		require.True(t, xerrors.As(err, &urlErr))
		assert.NotContains(t, err.Error(), "mark")
		return urlErr
	}
	redirectTo := func(t *testing.T, status int, location string) string {
		t.Helper()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功する要求のクエリは、そのままサーバーへ届く", func(t *testing.T) {
			t.Parallel()

			queries := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				queries <- r.URL.RawQuery
			}))
			t.Cleanup(srv.Close)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/path"+secrets, nil)
			require.NoError(t, err)

			resp, err := NewDisabledOutboundHTTPClient(true).Do(req)

			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.Equal(t, "mark=querymark", <-queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先の検査が拒否したとき、URL を直しても拒否と見分けられる", func(t *testing.T) {
			t.Parallel()

			got := send(context.Background(), t, NewDisabledOutboundHTTPClient(false), "http://127.0.0.1:1/path"+secrets)

			assert.Equal(t, "Get", got.Op)
			assert.Equal(t, "http://127.0.0.1:1/path", got.URL)
			assert.True(t, IsDestinationBlocked(got))
			assert.False(t, got.Timeout())
		})

		t.Run("キャンセルした要求は、URL を直しても context.Canceled のまま返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			got := send(ctx, t, NewDisabledOutboundHTTPClient(true), "http://127.0.0.1:1/path"+secrets)

			require.ErrorIs(t, got, context.Canceled)
			assert.Equal(t, "http://127.0.0.1:1/path", got.URL)
		})

		t.Run("期限の切れた要求は、URL を直しても期限切れと見分けられる", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer cancel()

			got := send(ctx, t, NewDisabledOutboundHTTPClient(true), "http://127.0.0.1:1/path"+secrets)

			require.ErrorIs(t, got, context.DeadlineExceeded)
			assert.True(t, got.Timeout())
			assert.True(t, got.Temporary())
		})

		t.Run("転送先への接続に失敗したときは、転送先の host と path だけを残す", func(t *testing.T) {
			t.Parallel()

			from := redirectTo(t, http.StatusTemporaryRedirect, "http://169.254.169.254/next?mark=nextmark")

			got := send(context.Background(), t, NewDisabledOutboundHTTPClient(true), from+"/path"+secrets)

			assert.Equal(t, "http://169.254.169.254/next", got.URL)
			assert.True(t, IsDestinationBlocked(got))
		})

		t.Run("追従しない 302 でも、解釈できない Location の値を残さない", func(t *testing.T) {
			t.Parallel()

			from := redirectTo(t, http.StatusFound, "http://example.com/%zz?mark=nextmark")

			got := send(context.Background(), t, NewDisabledOutboundHTTPClient(true), from+"/path"+secrets)

			require.ErrorIs(t, got, errUnparsableLocation)
			assert.Equal(t, from+"/path", got.URL)
		})

		t.Run("追従する 307 でも、解釈できない Location の値を残さない", func(t *testing.T) {
			t.Parallel()

			from := redirectTo(t, http.StatusTemporaryRedirect, "http://example.com/%zz?mark=nextmark")

			got := send(context.Background(), t, NewDisabledOutboundHTTPClient(true), from+"/path"+secrets)

			require.ErrorIs(t, got, errUnparsableLocation)
			assert.Equal(t, from+"/path", got.URL)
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
