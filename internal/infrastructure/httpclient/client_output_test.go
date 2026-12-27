package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientOutput(t *testing.T) {
	t.Parallel()

	const ds Downstream = "acct"
	const (
		querySecret  = "synthetic-query-secret"
		headerSecret = "synthetic-header-secret"
		receivable   = 16
	)

	call := func(t *testing.T, url string, attempts int) (*testkit.SpanRecorder, error) {
		t.Helper()

		rec := testkit.NewSpanRecorder(t)
		clk := clocktestkit.NewStepClock(time.Now(), 0)
		profile := DefaultProfile()
		profile.AllowPrivateNetwork = true
		profile.PropagateTrace = true
		profile.MaxAttempts = attempts
		c := New(
			otelhttpclient.NewHTTPClientTransport(rec.TracerProvider(), observability.NewTextMapPropagator()),
			clk, clk, NewRegistry(map[Downstream]Profile{ds: profile}), otelmetrics.NewNoopHTTPClientMetrics(t),
		)
		ctx, end := rec.StartSpan(context.Background(), "request")
		defer end()

		_, err := c.Do(ctx, NewRequest(MethodGet(), ds, url+"/rates?token="+querySecret,
			WithHeader(Header{"X-Api-Key": {headerSecret}})))

		return rec, err
	}

	assertNoSecret := func(t *testing.T, spans string, err error) {
		t.Helper()

		assert.Contains(t, spans, "/rates\"\n")
		for _, output := range []string{spans, err.Error()} {
			assert.NotContains(t, output, querySecret)
			assert.NotContains(t, output, headerSecret)
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再試行ごとに別のspanを作りそのspanを送信先へ伝える", func(t *testing.T) {
			t.Parallel()

			received := make(chan string, receivable)
			var failed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case received <- r.Header.Get("Traceparent"):
				default:
				}
				if failed.CompareAndSwap(false, true) {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			t.Cleanup(srv.Close)

			rec, err := call(t, srv.URL, 2)

			require.NoError(t, err)
			require.Len(t, received, 2)
			assert.Equal(t, "00-T1-1.1-01", rec.Relabel(<-received))
			assert.Equal(t, "00-T1-1.2-01", rec.Relabel(<-received))
			assert.Contains(t, rec.Render(), "\n1.1 \"GET\" kind=client status=Error:\"\" ")
			assert.Contains(t, rec.Render(), "\n1.2 \"GET\" kind=client status=Unset:\"\" ")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送信先が失敗を返しても秘密は送信先にだけ届く", func(t *testing.T) {
			t.Parallel()

			received := make(chan *http.Request, receivable)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case received <- r:
				default:
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)

			rec, err := call(t, srv.URL, 1)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertNoSecret(t, rec.Render(), err)
			require.Len(t, received, 1)
			r := <-received
			assert.Equal(t, "token="+querySecret, r.URL.RawQuery)
			assert.Equal(t, headerSecret, r.Header.Get("X-Api-Key"))
		})

		t.Run("読めない応答の中身を、エラーにもspanにも出さない", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_, _ = conn.Write([]byte("responsemark is not http\r\n\r\n"))
			}))
			t.Cleanup(srv.Close)

			rec, err := call(t, srv.URL, 1)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertNoSecret(t, rec.Render(), err)
			assert.NotContains(t, rec.Render(), "responsemark")
			assert.NotContains(t, xerrors.StackTrace(err), "responsemark")
		})

		t.Run("接続に失敗しても秘密を出さない", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.NotFoundHandler())
			srv.Close()

			rec, err := call(t, srv.URL, 1)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertNoSecret(t, rec.Render(), err)
		})
	})
}
