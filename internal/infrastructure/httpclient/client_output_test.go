package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClientSecretOutput は、クエリとヘッダーに載せた秘密の値が、返すエラーにも span にも出ないことを検証します。
func TestClientSecretOutput(t *testing.T) {
	t.Parallel()

	const (
		ds           Downstream = "acct"
		querySecret             = "synthetic-query-secret"
		headerSecret            = "synthetic-header-secret"
	)

	// call は、url へ秘密の値を載せて送り、返ったエラーと、その span の描画を返します。
	call := func(t *testing.T, url string) (string, error) {
		t.Helper()

		rec := testkit.NewSpanRecorder(t)
		clk := clocktestkit.NewStepClock(time.Now(), 0)
		profile := DefaultProfile()
		profile.AllowPrivateNetwork = true
		c, ok := New(
			observability.NewHTTPClientTransport(rec.TracerProvider(), observability.NewTextMapPropagator()),
			clk, clk, NewRegistry(map[Downstream]Profile{ds: profile}), observability.NewNoopHTTPClientMetrics(t),
		).(*client)
		require.True(t, ok)

		_, err := c.attempt(context.Background(), NewRequest(MethodGet(), ds, url+"/rates?token="+querySecret,
			WithHeader(Header{"X-Api-Key": {headerSecret}})), profile)

		return rec.Render(), err
	}

	assertNoSecret := func(t *testing.T, spans string, err error) {
		t.Helper()

		assert.Contains(t, spans, "/rates\"\n")
		for _, output := range []string{spans, err.Error()} {
			assert.NotContains(t, output, querySecret)
			assert.NotContains(t, output, headerSecret)
		}
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送信先が失敗を返しても秘密は送信先にだけ届く", func(t *testing.T) {
			t.Parallel()

			received := make(chan *http.Request, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)

			spans, err := call(t, srv.URL)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertNoSecret(t, spans, err)
			require.Len(t, received, 1)
			r := <-received
			assert.Equal(t, "token="+querySecret, r.URL.RawQuery)
			assert.Equal(t, headerSecret, r.Header.Get("X-Api-Key"))
		})

		t.Run("接続に失敗しても秘密を出さない", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.NotFoundHandler())
			srv.Close()

			spans, err := call(t, srv.URL)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertNoSecret(t, spans, err)
		})
	})
}
