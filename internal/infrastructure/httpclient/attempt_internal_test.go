package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/xerrors"
)

var errRead = xerrors.New("read failed")

// errReader は、常に read エラーを返す io.Reader です。
type errReader struct{}

// stallingBodyTransport は、本文の読み取りが ctx の終わりまで戻らない 200 の応答を返します。
type stallingBodyTransport struct{ onRead func() }

// unexpectedResponseTransport は、想定外の応答を返し、要求・本文の読み取り・Close の回数を数えます。
type unexpectedResponseTransport struct {
	status                  int
	requests, reads, closes atomic.Int32
}

type unexpectedBody struct{ transport *unexpectedResponseTransport }

type readerFunc func([]byte) (int, error)

func (errReader) Read([]byte) (int, error) { return 0, errRead }

func (rt stallingBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	body := readerFunc(func([]byte) (int, error) {
		rt.onRead()
		<-ctx.Done()
		return 0, context.Cause(ctx)
	})
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: req}, nil
}

func (rt *unexpectedResponseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.requests.Add(1)
	return &http.Response{
		StatusCode: rt.status,
		Body:       unexpectedBody{transport: rt},
		Request:    req,
	}, nil
}

func (b unexpectedBody) Read([]byte) (int, error) {
	b.transport.reads.Add(1)
	time.Sleep(time.Minute)
	return 0, io.EOF
}

func (b unexpectedBody) Close() error {
	b.transport.closes.Add(1)
	return nil
}

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func Test_client_attempt(t *testing.T) {
	t.Parallel()

	const ds Downstream = "acct"

	newClientWith := func(t *testing.T, transport *otelhttpclient.HTTPClientTransport) *client {
		t.Helper()
		clk := clocktestkit.NewStepClock(time.Now(), 0)
		c, ok := New(
			transport,
			clk,
			clk,
			NewRegistry(map[Downstream]Profile{ds: DefaultProfile()}),
			otelmetrics.NewNoopHTTPClientMetrics(t),
		).(*client)
		require.True(t, ok)
		return c
	}

	newTestClient := func(t *testing.T) *client {
		t.Helper()
		return newClientWith(t, otelhttpclient.NewNoopHTTPClientTransport(t))
	}

	// newGuardedClient は、SSRF ガードを有効にしたままの client を返します。
	// httptest サーバーは loopback で待ち受けるため、AllowPrivateNetwork の値がそのまま接続可否に現れます。
	newGuardedClient := func(t *testing.T) *client {
		t.Helper()
		return newClientWith(t, otelhttpclient.NewGuardedHTTPClientTransport(t))
	}

	// newHeaderCapturingServer は、受信したリクエストヘッダを保持する httptest サーバーを返します。
	newHeaderCapturingServer := func(t *testing.T) (*httptest.Server, *atomic.Pointer[http.Header]) {
		t.Helper()
		var received atomic.Pointer[http.Header]
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			header := r.Header.Clone()
			received.Store(&header)
		}))
		t.Cleanup(srv.Close)
		return srv, &received
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2xx はステータス・ヘッダ・ボディを詰めた Response を返す", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Kind", "ok")
				_, _ = w.Write([]byte("body"))
			}))
			t.Cleanup(srv.Close)

			resp, _, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), DefaultProfile())

			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, []string{"ok"}, resp.Header["X-Kind"])
			assert.Equal(t, []byte("body"), resp.Body)
		})

		t.Run("Profile が trace 伝搬を許可する場合は traceparent を下流へ送る", func(t *testing.T) {
			t.Parallel()

			srv, received := newHeaderCapturingServer(t)
			ctx, endSpan := observability.NewStubSpanContext(t)
			t.Cleanup(endSpan)

			profile := DefaultProfile()
			profile.PropagateTrace = true

			_, _, err := newTestClient(t).attempt(ctx, NewRequest(MethodGet(), ds, srv.URL), profile)

			require.NoError(t, err)
			header := received.Load()
			require.NotNil(t, header)
			assert.NotEmpty(t, header.Get("Traceparent"))
		})

		t.Run("Profile が trace 伝搬を止める場合は traceparent を下流へ送らない", func(t *testing.T) {
			t.Parallel()

			srv, received := newHeaderCapturingServer(t)
			ctx, endSpan := observability.NewStubSpanContext(t)
			t.Cleanup(endSpan)

			profile := DefaultProfile()
			profile.PropagateTrace = false

			_, _, err := newTestClient(t).attempt(ctx, NewRequest(MethodGet(), ds, srv.URL), profile)

			require.NoError(t, err)
			header := received.Load()
			require.NotNil(t, header)
			assert.Empty(t, header.Get("Traceparent"))
		})

		t.Run("Profile が private 網を許可する場合は loopback 宛ての接続が成立する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Cleanup(srv.Close)

			profile := DefaultProfile()
			profile.AllowPrivateNetwork = true

			resp, _, err := newGuardedClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), profile)

			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Profile が private 網を許可しない場合は loopback 宛ての接続を拒否する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Cleanup(srv.Close)

			profile := DefaultProfile()
			profile.AllowPrivateNetwork = false

			resp, _, err := newGuardedClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), profile)

			require.ErrorIs(t, err, ErrDestinationBlocked)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
		})

		t.Run("private 網の可否を書かない Profile は loopback 宛ての接続を拒否する", func(t *testing.T) {
			t.Parallel()

			srv, received := newHeaderCapturingServer(t)

			resp, _, err := newGuardedClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), DefaultProfile())

			require.ErrorIs(t, err, ErrDestinationBlocked)
			assert.Nil(t, resp)
			assert.Nil(t, received.Load())
		})

		t.Run("URL が不正な場合は送信せず ErrInvalidArgument を返す", func(t *testing.T) {
			t.Parallel()

			resp, _, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, "://invalid"), DefaultProfile())

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Nil(t, resp)
		})

		t.Run("接続に失敗した場合は transport エラーとして正規化する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			url := srv.URL
			srv.Close() // 接続先を落として transport 失敗を確定させる

			resp, _, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, url), DefaultProfile())

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
		})

		t.Run("ボディが上限を超える場合は errResponseTooLarge をそのまま返す", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("too long body"))
			}))
			t.Cleanup(srv.Close)

			profile := DefaultProfile()
			profile.MaxResponseBytes = 1

			resp, outcome, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), profile)

			require.ErrorIs(t, err, errResponseTooLarge)
			assert.Equal(t, attemptSucceeded, outcome)
			assert.Nil(t, resp)
		})

		t.Run("ボディの読み取り自体が失敗した場合は transport エラーとして正規化する", func(t *testing.T) {
			t.Parallel()

			// Content-Length を過大申告したまま接続を切り、上限超過ではない純粋な read 失敗を起こす。
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hj, ok := w.(http.Hijacker)
				if !ok {
					return
				}
				conn, buf, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello")
				_ = buf.Flush()
				_ = conn.Close()
			}))
			t.Cleanup(srv.Close)

			resp, outcome, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), DefaultProfile())

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, errResponseTooLarge) // 上限超過ではなく read 失敗として扱う
			assert.Equal(t, attemptFailed, outcome)
			assert.Nil(t, resp)
		})

		t.Run("ボディの読み取り中に呼び出し元がキャンセルした場合は判定なしにする", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			c := newTestClient(t)
			c.httpClient.Transport = stallingBodyTransport{onRead: cancel}

			_, outcome, err := c.attempt(ctx, NewRequest(MethodGet(), ds, "http://downstream.test"), DefaultProfile())

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, attemptIgnored, outcome)
		})

		t.Run("ボディの読み取り中に PerAttemptTimeout を超えた場合は失敗にする", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				profile := DefaultProfile()
				start := time.Now()
				var reads atomic.Int32
				c := newTestClient(t)
				c.httpClient.Transport = stallingBodyTransport{onRead: func() { reads.Add(1) }}

				_, outcome, err := c.attempt(context.Background(), NewRequest(MethodGet(), ds, "http://downstream.test"), profile)

				require.ErrorIs(t, err, apperror.ErrUnavailable)
				assert.Equal(t, int32(1), reads.Load())
				assert.Equal(t, profile.PerAttemptTimeout, time.Since(start))
				assert.Equal(t, attemptFailed, outcome)
			})
		})

		t.Run("想定外の応答でも、制限時間の中で失敗として返り、本文を閉じる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				profile := DefaultProfile()
				c := newTestClient(t)
				for status := range http.StatusOK {
					start := time.Now()
					transport := &unexpectedResponseTransport{status: status}
					c.httpClient.Transport = transport

					resp, outcome, err := c.attempt(context.Background(), NewRequest(MethodGet(), ds, "http://downstream.test"), profile)

					require.ErrorIs(t, err, apperror.ErrUnavailable)
					assert.Nil(t, resp, "status=%d", status)
					assert.Equal(t, attemptFailed, outcome, "status=%d", status)
					assert.LessOrEqual(t, time.Since(start), profile.PerAttemptTimeout, "status=%d", status)
					assert.Zero(t, transport.reads.Load(), "status=%d", status)
					assert.Equal(t, int32(1), transport.closes.Load(), "status=%d", status)
				}
			})
		})

		t.Run("エラーステータスは Response を保ったまま対応するアプリエラーを返す", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("down"))
			}))
			t.Cleanup(srv.Close)

			resp, _, err := newTestClient(t).attempt(context.Background(), NewRequest(MethodGet(), ds, srv.URL), DefaultProfile())

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp) // 呼び出し元が status / body を見られるよう Response は返す
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Equal(t, []byte("down"), resp.Body)
		})
	})
}

func Test_unansweredOutcome(t *testing.T) {
	t.Parallel()

	errRefused := xerrors.New("connection refused")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出し元がキャンセルした場合は判定なしにする", func(t *testing.T) {
			t.Parallel()

			caller, cancelCaller := context.WithCancel(context.Background())
			ctx, cancel := context.WithTimeoutCause(caller, time.Hour, errClientTimeout)
			t.Cleanup(cancel)
			cancelCaller()

			assert.Equal(t, attemptIgnored, unansweredOutcome(ctx, ctx.Err()))
		})

		t.Run("呼び出し元の期限が先に切れた場合は判定なしにする", func(t *testing.T) {
			t.Parallel()

			caller, cancelCaller := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			t.Cleanup(cancelCaller)
			ctx, cancel := context.WithTimeoutCause(caller, time.Hour, errClientTimeout)
			t.Cleanup(cancel)

			assert.Equal(t, attemptIgnored, unansweredOutcome(ctx, ctx.Err()))
		})

		t.Run("ctx が終わっていない transport 失敗は失敗にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, attemptFailed, unansweredOutcome(context.Background(), errRefused))
		})

		t.Run("transport 失敗の後に呼び出し元が終わっても失敗のままにする", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			assert.Equal(t, attemptFailed, unansweredOutcome(ctx, errRefused))
		})

		t.Run("呼び出し元が独自の理由でキャンセルした場合も判定なしにする", func(t *testing.T) {
			t.Parallel()

			errShutdown := xerrors.New("caller shutdown")
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errShutdown)

			assert.Equal(t, attemptIgnored, unansweredOutcome(ctx, errShutdown))
		})

		t.Run("substrate の期限が切れた後に呼び出し元が終わっても失敗のままにする", func(t *testing.T) {
			t.Parallel()

			caller, cancelCaller := context.WithCancel(context.Background())
			ctx, cancel := context.WithTimeoutCause(caller, -time.Second, errClientTimeout)
			t.Cleanup(cancel)
			cancelCaller()

			assert.Equal(t, attemptFailed, unansweredOutcome(ctx, ctx.Err()))
		})
	})
}

func Test_readBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限以内のボディを読み切って返す", func(t *testing.T) {
			t.Parallel()

			data, err := readBody(strings.NewReader("hello"), 10)

			require.NoError(t, err)
			assert.Equal(t, []byte("hello"), data)
		})

		t.Run("上限ちょうどのボディは読み切れる", func(t *testing.T) {
			t.Parallel()

			data, err := readBody(strings.NewReader("hello"), 5)

			require.NoError(t, err)
			assert.Equal(t, []byte("hello"), data)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を超えるボディはerrResponseTooLargeを返す", func(t *testing.T) {
			t.Parallel()

			data, err := readBody(strings.NewReader("hello"), 4)

			require.ErrorIs(t, err, errResponseTooLarge)
			assert.Nil(t, data)
		})

		t.Run("read中のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			_, err := readBody(errReader{}, 10)

			require.ErrorIs(t, err, errRead)
		})
	})
}
