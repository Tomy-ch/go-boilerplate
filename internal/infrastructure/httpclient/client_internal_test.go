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
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/usecase/boundary/clock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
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

func Test_Request_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須項目が揃っていればnilを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "sample", method: MethodGet(), url: "http://example.com"}

			require.NoError(t, req.validate())
		})

		t.Run("AllowRetryありでも冪等性キーがあればnilを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{
				downstream:     "sample",
				method:         MethodPost(),
				url:            "http://example.com",
				allowRetry:     true,
				idempotencyKey: "key-1",
			}

			require.NoError(t, req.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Downstreamが空ならerrDownstreamRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "", method: MethodGet(), url: "http://example.com"}

			require.ErrorIs(t, req.validate(), errDownstreamRequired)
		})

		t.Run("Methodがゼロ値ならerrMethodRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "sample", method: Method{}, url: "http://example.com"}

			require.ErrorIs(t, req.validate(), errMethodRequired)
		})

		t.Run("AllowRetryありで冪等性キーが空ならerrIdempotencyKeyRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{
				downstream: "sample",
				method:     MethodPost(),
				url:        "http://example.com",
				allowRetry: true,
			}

			require.ErrorIs(t, req.validate(), errIdempotencyKeyRequired)
		})

		t.Run("WithRetryの空白だけのキーはerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithRetry("   "))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})

		t.Run("WithIdempotencyKeyの前に空白があるキーはerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithIdempotencyKey(" k1"))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})

		t.Run("後に指定した不正なキーで上書きするとerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithRetry("k1"), WithIdempotencyKey("a\nb"))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})
	})
}

func Test_isValidIdempotencyKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDは有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("0193e1f2-7c1a-7000-8000-000000000001"))
		})

		t.Run("途中の空白は有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("a b"))
		})

		t.Run("途中のタブは有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("a\tb"))
		})

		t.Run("非ASCIIの文字は有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("注文-1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字は無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(""))
		})

		t.Run("空白だけなら無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(" "))
		})

		t.Run("前に空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(" k1"))
		})

		t.Run("後に空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("k1 "))
		})

		t.Run("前にタブがあると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("\tk1"))
		})

		t.Run("後に全角の空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("k1\u3000"))
		})

		t.Run("改行を含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\nb"))
		})

		t.Run("制御文字の下限のNULを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x00b"))
		})

		t.Run("制御文字の上限の0x1Fを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x1fb"))
		})

		t.Run("DELを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x7fb"))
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

func Test_client_doWithRetry(t *testing.T) {
	t.Parallel()

	const breakerDS Downstream = "breaker"

	breakerProfile := func() Profile {
		profile := DefaultProfile()
		profile.MaxAttempts = 1
		profile.OverallTimeout = time.Minute
		profile.PerAttemptTimeout = 30 * time.Second
		profile.Breaker.HalfOpenProbes = 1
		return profile
	}

	newBreakerClient := func(
		t *testing.T, transport *otelhttpclient.HTTPClientTransport, profile Profile,
	) (*client, *breaker) {
		t.Helper()
		clk := clocktestkit.NewStepClock(time.Now(), 0)
		c, ok := New(
			transport,
			clk,
			clk,
			NewRegistry(map[Downstream]Profile{breakerDS: profile}),
			otelmetrics.NewNoopHTTPClientMetrics(t),
		).(*client)
		require.True(t, ok)
		return c, c.breakers.get(breakerDS, profile.Breaker)
	}

	// newRetryClient は、40 秒後の再試行を求める 503 を常に返す server へ送る client と、計測の記録器と、届いた要求の数を返します。
	newRetryClient := func(
		t *testing.T, sleeper clock.Sleeper, clk clock.Clock, profile Profile,
	) (*client, *testkit.MetricRecorder, *atomic.Int32, string) {
		t.Helper()
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.Header().Set("Retry-After", "40")
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		rec := testkit.NewMetricRecorder(t)
		hm, err := otelmetrics.NewHTTPClientMetrics(rec.MeterProvider())
		require.NoError(t, err)
		c, ok := New(
			otelhttpclient.NewNoopHTTPClientTransport(t),
			sleeper,
			clk,
			NewRegistry(map[Downstream]Profile{breakerDS: profile}),
			hm,
		).(*client)
		require.True(t, ok)
		return c, rec, &hits, srv.URL
	}

	retryingProfile := func() Profile {
		profile := breakerProfile()
		profile.MaxAttempts = 3
		profile.RetryBudgetRatio = 1
		return profile
	}
	initialTokens := retryBudgetInitialTokens + retryingProfile().RetryBudgetRatio

	assertNoRetryCounted := func(t *testing.T, c *client, rec *testkit.MetricRecorder) {
		t.Helper()
		assert.InDelta(t, initialTokens, c.budget.tokens[breakerDS], 1e-9)
		assert.NotContains(t, rec.Render(t), "httpclient.retries")
	}

	// newHangingServer は、応答せずに切断を待つ server と、要求が届くたびに値を流す channel を返します。
	newHangingServer := func(t *testing.T) (*httptest.Server, <-chan struct{}) {
		t.Helper()
		arrived := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		return srv, arrived
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("retry を 1 回始めると budget と計測が 1 回分だけ動く", func(t *testing.T) {
			t.Parallel()

			profile := retryingProfile()
			profile.MaxAttempts = 2
			var c *client
			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, time.Duration) error {
					assert.InDelta(t, initialTokens-retryBudgetRetryCost, c.budget.tokens[breakerDS], 1e-9, "待つ前に引く")
					return nil
				})
			c, rec, hits, url := newRetryClient(t, sleeper, clocktestkit.NewStepClock(time.Now(), 0), profile)

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(2), hits.Load())
			assert.InDelta(t, initialTokens-retryBudgetRetryCost, c.budget.tokens[breakerDS], 1e-9)
			assert.Regexp(t, `httpclient\.retries .*\n  \{downstream=STRING:"breaker"\} value=1\n`, rec.Render(t))
		})

		t.Run("始めた retry の数だけ budget と計測が動く", func(t *testing.T) {
			t.Parallel()

			clk := clocktestkit.NewStepClock(time.Now(), 0)
			c, rec, hits, url := newRetryClient(t, clk, clk, retryingProfile())

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(3), hits.Load())
			assert.InDelta(t, initialTokens-2*retryBudgetRetryCost, c.budget.tokens[breakerDS], 1e-9)
			assert.Regexp(t, `httpclient\.retries .*\n  \{downstream=STRING:"breaker"\} value=2\n`, rec.Render(t))
		})

		t.Run("half-open のプローブを呼び出し元がキャンセルしても復旧せず次のプローブを通す", func(t *testing.T) {
			t.Parallel()

			srv, arrived := newHangingServer(t)
			c, br := newBreakerClient(t, otelhttpclient.NewNoopHTTPClientTransport(t), breakerProfile())
			br.toHalfOpen()
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go func() {
				select {
				case <-arrived:
					cancel()
				case <-ctx.Done():
				}
			}()

			_, err := c.Do(ctx, NewRequest(MethodGet(), breakerDS, srv.URL))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.Equal(t, breakerHalfOpen, br.currentState())
			allowed, _ := br.allow(time.Now())
			assert.True(t, allowed)
		})

		t.Run("呼び出し元の期限切れは breaker の失敗に数えない", func(t *testing.T) {
			t.Parallel()

			srv, _ := newHangingServer(t)
			c, br := newBreakerClient(t, otelhttpclient.NewNoopHTTPClientTransport(t), breakerProfile())
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			t.Cleanup(cancel)

			_, err := c.Do(ctx, NewRequest(MethodGet(), breakerDS, srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Empty(t, br.window.failed)
		})

		t.Run("half-open で接続先の拒否が続いても復旧しない", func(t *testing.T) {
			t.Parallel()

			srv, _ := newHangingServer(t)
			profile := breakerProfile()
			profile.AllowPrivateNetwork = false
			c, br := newBreakerClient(t, otelhttpclient.NewGuardedHTTPClientTransport(t), profile)
			br.toHalfOpen()

			for range 3 {
				_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, srv.URL))
				require.ErrorIs(t, err, ErrDestinationBlocked)
			}

			assert.Equal(t, breakerHalfOpen, br.currentState())
		})

		t.Run("half-open でリクエストを組み立てられなくても復旧しない", func(t *testing.T) {
			t.Parallel()

			c, br := newBreakerClient(t, otelhttpclient.NewNoopHTTPClientTransport(t), breakerProfile())
			br.toHalfOpen()

			for range 2 {
				_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, "://invalid"))
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			}

			assert.Equal(t, breakerHalfOpen, br.currentState())
		})

		t.Run("待機中に中断された retry は budget と計測に残らない", func(t *testing.T) {
			t.Parallel()

			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(context.Canceled)
			c, rec, hits, url := newRetryClient(t, sleeper, clocktestkit.NewStepClock(time.Now(), 0), retryingProfile())

			resp, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, resp)
			assert.Equal(t, int32(1), hits.Load())
			assertNoRetryCounted(t, c, rec)
		})

		t.Run("待機が成功を返しても呼び出し元が終わっていれば retry しない", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, time.Duration) error {
					cancel()
					return nil
				})
			c, rec, hits, url := newRetryClient(t, sleeper, clocktestkit.NewStepClock(time.Now(), 0), retryingProfile())

			_, err := c.Do(ctx, NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, int32(1), hits.Load())
			assertNoRetryCounted(t, c, rec)
		})

		t.Run("自分の失敗で breaker が開いた場合は budget と計測が動かない", func(t *testing.T) {
			t.Parallel()

			profile := retryingProfile()
			profile.Breaker.MinRequests = 1
			clk := clocktestkit.NewStepClock(time.Now(), 0)
			c, rec, hits, url := newRetryClient(t, clk, clk, profile)

			resp, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Equal(t, int32(1), hits.Load())
			assertNoRetryCounted(t, c, rec)
		})

		t.Run("呼び出し元の期限までに待機が終わらない場合は待たずに直前の応答を返す", func(t *testing.T) {
			t.Parallel()

			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			c, rec, hits, url := newRetryClient(t, sleeper, clocktestkit.NewStepClock(time.Unix(0, 0), 0), retryingProfile())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			t.Cleanup(cancel)

			resp, err := c.Do(ctx, NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Equal(t, int32(1), hits.Load())
			assertNoRetryCounted(t, c, rec)
		})

		t.Run("budget が尽きていれば待機せずに直前の応答を返す", func(t *testing.T) {
			t.Parallel()

			profile := retryingProfile()
			profile.RetryBudgetRatio = 0
			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			c, _, hits, url := newRetryClient(t, sleeper, clocktestkit.NewStepClock(time.Now(), 0), profile)
			c.budget.tokens[breakerDS] = 0

			resp, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.NotNil(t, resp)
			assert.Equal(t, int32(1), hits.Load())
		})

		t.Run("想定外の応答は再試行し、通信の失敗として breaker と計測に入る", func(t *testing.T) {
			t.Parallel()

			clk := clocktestkit.NewStepClock(time.Now(), 0)
			c, rec, _, _ := newRetryClient(t, clk, clk, retryingProfile())
			transport := &unexpectedResponseTransport{status: http.StatusOK - 1}
			c.httpClient.Transport = transport

			synctest.Test(t, func(t *testing.T) {
				_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, "http://downstream.test"))
				require.ErrorIs(t, err, apperror.ErrUnavailable)
			})

			assert.Equal(t, int32(3), transport.requests.Load())
			assert.Zero(t, transport.reads.Load())
			assert.Equal(t, int32(3), transport.closes.Load())
			assert.Equal(t, []bool{true, true, true}, c.breakers.get(breakerDS, retryingProfile().Breaker).window.failed)
			assert.InDelta(t, initialTokens-2*retryBudgetRetryCost, c.budget.tokens[breakerDS], 1e-9)
			rendered := rec.Render(t)
			assert.Regexp(t, ` httpclient\.retries .*\n  \{downstream=STRING:"breaker"\} value=2\n(?:\S|$)`, rendered)
			assert.Regexp(t, ` httpclient\.errors .*\n  \{downstream=STRING:"breaker" reason=STRING:"transport"\} value=1\n(?:\S|$)`, rendered)
			assert.Equal(t, 1, strings.Count(rendered, "httpclient.errors"))
			assert.NotContains(t, rendered, "httpclient.requests")
		})

		t.Run("再試行できない要求は、想定外の応答でも送り直さない", func(t *testing.T) {
			t.Parallel()

			clk := clocktestkit.NewStepClock(time.Now(), 0)
			c, rec, _, _ := newRetryClient(t, clk, clk, retryingProfile())
			transport := &unexpectedResponseTransport{status: http.StatusOK - 1}
			c.httpClient.Transport = transport

			synctest.Test(t, func(t *testing.T) {
				_, err := c.Do(context.Background(), NewRequest(MethodPost(), breakerDS, "http://downstream.test"))
				require.ErrorIs(t, err, apperror.ErrUnavailable)
			})

			assert.Equal(t, int32(1), transport.requests.Load())
			assert.Zero(t, transport.reads.Load())
			assert.Equal(t, int32(1), transport.closes.Load())
			assert.Equal(t, []bool{true}, c.breakers.get(breakerDS, retryingProfile().Breaker).window.failed)
			assertNoRetryCounted(t, c, rec)
			rendered := rec.Render(t)
			assert.Regexp(t, ` httpclient\.errors .*\n  \{downstream=STRING:"breaker" reason=STRING:"transport"\} value=1\n(?:\S|$)`, rendered)
			assert.Equal(t, 1, strings.Count(rendered, "httpclient.errors"))
			assert.NotContains(t, rendered, "httpclient.requests")
		})

		t.Run("PerAttemptTimeout の超過は breaker の失敗に数える", func(t *testing.T) {
			t.Parallel()

			srv, _ := newHangingServer(t)
			profile := breakerProfile()
			profile.PerAttemptTimeout = 200 * time.Millisecond
			c, br := newBreakerClient(t, otelhttpclient.NewNoopHTTPClientTransport(t), profile)

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, []bool{true}, br.window.failed)
		})

		t.Run("OverallTimeout の超過は breaker の失敗に数える", func(t *testing.T) {
			t.Parallel()

			srv, _ := newHangingServer(t)
			profile := breakerProfile()
			profile.OverallTimeout = 200 * time.Millisecond
			c, br := newBreakerClient(t, otelhttpclient.NewNoopHTTPClientTransport(t), profile)

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), breakerDS, srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, []bool{true}, br.window.failed)
		})

		t.Run("deadline で打ち切られた retry は budget を消費せず残量が実施 retry 数に一致する", func(t *testing.T) {
			t.Parallel()

			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)

			profile := DefaultProfile()
			profile.MaxAttempts = 20
			// backoff は極小にし、打ち切りは StepClock(20s/step) と OverallTimeout(60s) の関係のみで決める。
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			profile.OverallTimeout = 60 * time.Second
			profile.PerAttemptTimeout = 10 * time.Second // 既定 3s より広く取り、実時間側を打ち切り要因から外す
			profile.RetryBudgetRatio = 100               // budget が deadline より先に絞らないよう十分に確保
			profile.Breaker.MinRequests = 1 << 30        // breaker を開かせない
			const ds Downstream = "acct"
			registry := NewRegistry(map[Downstream]Profile{ds: profile})

			// Sleep で fake 時刻を 20s/サイクル進める clock を注入し、打ち切りを注入 clock 基準の
			// canRetryWithin（overallDeadline 到達）のみに担わせる（jitter 非依存）。
			// OverallTimeout / PerAttemptTimeout の実時間 ctx タイマーは、fake sleep が実待機せず
			// 往復先も httptest サーバのためテストが ms オーダーで完了し、発火しない。
			fakeClock := clocktestkit.NewStepClock(time.Now().Add(time.Hour), 20*time.Second)
			c, ok := New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				fakeClock,
				fakeClock,
				registry,
				otelmetrics.NewNoopHTTPClientMetrics(t),
			).(*client)
			require.True(t, ok)

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), ds, srv.URL))
			require.ErrorIs(t, err, apperror.ErrUnavailable)

			// 20s/step × 3 backoff で fakeNow がちょうど deadline(60s) に達し、hits=4（= retry 3 回）。
			// 4 回目の attempt は canRetryWithin=false で打ち切られ、budget を消費しない。
			require.Equal(t, int32(4), hits.Load())

			initial := min(retryBudgetMaxTokens, retryBudgetInitialTokens+profile.RetryBudgetRatio)
			retriesPerformed := hits.Load() - 1
			assert.InDelta(t, initial-float64(retriesPerformed)*retryBudgetRetryCost, c.budget.tokens[ds], 1e-9)
		})

		t.Run("接続先の検査が拒否した要求は budget を消費しない", func(t *testing.T) {
			t.Parallel()

			const ds Downstream = "guarded"
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
			t.Cleanup(srv.Close)
			profile := DefaultProfile()
			profile.AllowPrivateNetwork = false
			c, ok := New(
				otelhttpclient.NewGuardedHTTPClientTransport(t),
				clocktestkit.NewNoopSleeper(t),
				clocktestkit.NewStepClock(time.Now(), 0),
				NewRegistry(map[Downstream]Profile{ds: profile}),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			).(*client)
			require.True(t, ok)

			_, err := c.Do(context.Background(), NewRequest(MethodGet(), ds, srv.URL))

			require.ErrorIs(t, err, ErrDestinationBlocked)
			assert.Zero(t, hits.Load())
			initial := min(retryBudgetMaxTokens, retryBudgetInitialTokens+profile.RetryBudgetRatio)
			assert.InDelta(t, initial, c.budget.tokens[ds], 1e-9)
		})
	})
}

func Test_client_recordOutcome(t *testing.T) {
	t.Parallel()

	// newRecordingClient は、計上内容を読み出せる metrics を背にした client を返す。
	newRecordingClient := func(t *testing.T) (*client, *otelmetrics.ObservedHTTPClientMetrics) {
		t.Helper()
		obs := otelmetrics.NewObservedHTTPClientMetrics(t)
		clk := clocktestkit.NewStepClock(time.Now(), 0)
		c, ok := New(
			otelhttpclient.NewNoopHTTPClientTransport(t),
			clk,
			clk,
			NewRegistry(nil),
			obs.HTTPClientMetrics,
		).(*client)
		require.True(t, ok)
		return c, obs
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功応答は status_class 付きで requests のみ計上する", func(t *testing.T) {
			t.Parallel()

			c, obs := newRecordingClient(t)

			c.recordOutcome(context.Background(), "acct", &Response{StatusCode: http.StatusOK}, nil)

			assert.Equal(t, []string{"2xx"}, obs.LabelValues(t, "httpclient.requests", "status_class"))
			assert.Empty(t, obs.LabelValues(t, "httpclient.errors", "reason"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答ありのエラーは http_ + status_class を reason に計上する", func(t *testing.T) {
			t.Parallel()

			c, obs := newRecordingClient(t)

			c.recordOutcome(
				context.Background(), "acct", &Response{StatusCode: http.StatusServiceUnavailable}, apperror.ErrUnavailable,
			)

			assert.Equal(t, []string{"http_5xx"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})

		t.Run("サーキット開放は circuit_open を reason に計上する", func(t *testing.T) {
			t.Parallel()

			c, obs := newRecordingClient(t)

			c.recordOutcome(context.Background(), "acct", nil, errCircuitOpen)

			assert.Equal(t, []string{"circuit_open"}, obs.LabelValues(t, "httpclient.errors", "reason"))
			// 応答が無いので requests は計上しない。
			assert.Empty(t, obs.LabelValues(t, "httpclient.requests", "status_class"))
		})

		t.Run("キャンセルは canceled を reason に計上する", func(t *testing.T) {
			t.Parallel()

			c, obs := newRecordingClient(t)

			c.recordOutcome(context.Background(), "acct", nil, apperror.ErrCanceled)

			assert.Equal(t, []string{"canceled"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})

		t.Run("分類できないエラーは transport を reason に計上する", func(t *testing.T) {
			t.Parallel()

			c, obs := newRecordingClient(t)

			c.recordOutcome(context.Background(), "acct", nil, xerrors.New("dial failed"))

			assert.Equal(t, []string{"transport"}, obs.LabelValues(t, "httpclient.errors", "reason"))
		})
	})
}

func Test_client_stopByBreaker(t *testing.T) {
	t.Parallel()

	const ds Downstream = "stopped"

	newBudgetClient := func() *client {
		budget := newRetryBudget()
		budget.refill(ds, 0)
		return &client{budget: budget}
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初回の拒否は errCircuitOpen を返し budget を変えない", func(t *testing.T) {
			t.Parallel()

			c := newBudgetClient()

			resp, err := c.stopByBreaker(ds, 1, nil, nil)

			require.ErrorIs(t, err, errCircuitOpen)
			assert.Nil(t, resp)
			assert.InDelta(t, retryBudgetInitialTokens, c.budget.tokens[ds], 1e-9)
		})

		t.Run("retry の拒否は直前の応答とエラーを返し budget を戻す", func(t *testing.T) {
			t.Parallel()

			c := newBudgetClient()
			require.True(t, c.budget.tryConsume(ds))
			last := &Response{StatusCode: http.StatusServiceUnavailable}
			errLast := xerrors.Wrap(apperror.ErrUnavailable, "last attempt")

			resp, err := c.stopByBreaker(ds, 2, last, errLast)

			require.ErrorIs(t, err, errLast)
			require.NotErrorIs(t, err, errCircuitOpen)
			assert.Same(t, last, resp)
			assert.InDelta(t, retryBudgetInitialTokens, c.budget.tokens[ds], 1e-9)
		})

		t.Run("直前の試行で応答が無い retry の拒否は errCircuitOpen を返し budget を戻す", func(t *testing.T) {
			t.Parallel()

			c := newBudgetClient()
			require.True(t, c.budget.tryConsume(ds))

			resp, err := c.stopByBreaker(ds, 2, nil, apperror.ErrUnavailable)

			require.ErrorIs(t, err, errCircuitOpen)
			assert.Nil(t, resp)
			assert.InDelta(t, retryBudgetInitialTokens, c.budget.tokens[ds], 1e-9)
		})
	})
}

func Test_client_canRetryWithin(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	// newFixedClockClient は、時刻が進まない clock を持つ client を返す。
	newFixedClockClient := func() *client {
		return &client{clk: clocktestkit.NewStepClock(base, 0)}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("backoff待機後も期限より前なら次の試行を許可する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, newFixedClockClient().canRetryWithin(retryDeadline{overall: base.Add(time.Second)}, 999*time.Millisecond))
		})

		t.Run("呼び出し元の期限は注入した時計ではなく実時刻で比べる", func(t *testing.T) {
			t.Parallel()

			ahead := time.Now().Add(24 * time.Hour)
			c := &client{clk: clocktestkit.NewStepClock(ahead, 0)}
			deadline := retryDeadline{overall: ahead.Add(time.Hour), caller: time.Now().Add(time.Hour)}

			assert.True(t, c.canRetryWithin(deadline, time.Minute))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("backoff待機後が期限ちょうどなら次の試行を許可しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, newFixedClockClient().canRetryWithin(retryDeadline{overall: base.Add(time.Second)}, time.Second))
		})

		t.Run("backoff待機後が期限を超えるなら次の試行を許可しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, newFixedClockClient().canRetryWithin(retryDeadline{overall: base.Add(time.Second)}, 2*time.Second))
		})

		t.Run("既に期限を過ぎている場合は待機なしでも次の試行を許可しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, newFixedClockClient().canRetryWithin(retryDeadline{overall: base.Add(-time.Second)}, 0))
		})

		t.Run("backoff待機後が呼び出し元の期限を超えるなら次の試行を許可しない", func(t *testing.T) {
			t.Parallel()

			deadline := retryDeadline{overall: base.Add(time.Hour), caller: time.Now().Add(time.Minute)}

			assert.False(t, newFixedClockClient().canRetryWithin(deadline, 2*time.Minute))
		})
	})
}

func Test_client_sleepBeforeRetry(t *testing.T) {
	t.Parallel()

	newSleepingClient := func(t *testing.T, sleepErr error) *client {
		t.Helper()
		sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
		sleeper.EXPECT().Sleep(gomock.Any(), time.Second).Return(sleepErr)
		return &client{sleeper: sleeper}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機が終わり ctx が続いていれば nil を返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, newSleepingClient(t, nil).sleepBeforeRetry(context.Background(), time.Second))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			err := newSleepingClient(t, context.DeadlineExceeded).sleepBeforeRetry(context.Background(), time.Second)

			require.ErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("待機中に ctx が終わっていれば、待機が成功してもそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			sleeper.EXPECT().Sleep(ctx, time.Second).
				DoAndReturn(func(context.Context, time.Duration) error {
					cancel()
					return nil
				})

			err := (&client{sleeper: sleeper}).sleepBeforeRetry(ctx, time.Second)

			require.ErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_noFollowRedirect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リダイレクトを追従せず最終レスポンスを返す指示を返す", func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/redirected", nil,
			)
			require.NoError(t, err)

			require.ErrorIs(t, noFollowRedirect(req, []*http.Request{req}), http.ErrUseLastResponse)
		})
	})
}
