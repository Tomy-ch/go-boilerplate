package httpclient

import (
	"context"
	_ "embed"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
)

const (
	outboundQuery  = "token=synthetic-query-secret"
	outboundHeader = "synthetic-header-secret"
)

var (
	//go:embed testdata/http_client_redirect.golden
	httpClientRedirectGolden string
	//go:embed testdata/http_client_not_followed.golden
	httpClientNotFollowedGolden string
	//go:embed testdata/http_client_blocked.golden
	httpClientBlockedGolden string
	//go:embed testdata/http_client_failed.golden
	httpClientFailedGolden string
)

type upstream struct {
	*httptest.Server

	mu       sync.Mutex
	received []*http.Request
}

// newUpstream は、/start には status と location を、ほかのパスには 200 を返す upstream を起動します。
func newUpstream(t *testing.T, status int, location string) *upstream {
	t.Helper()

	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.received = append(u.received, r)
		u.mu.Unlock()
		if r.URL.Path != "/start" {
			return
		}
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(u.Close)

	return u
}

func (u *upstream) requests() []*http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()

	return append([]*http.Request(nil), u.received...)
}

func (u *upstream) render(t *testing.T, rec *testkit.SpanRecorder) string {
	t.Helper()

	parsed, err := url.Parse(u.URL)
	require.NoError(t, err)

	return strings.NewReplacer(
		`server.port=INT64:"`+parsed.Port()+`"`, `server.port=INT64:"<port>"`,
		`url.full=STRING:"http://`+parsed.Host+`/`, `url.full=STRING:"http://`+parsed.Hostname()+`:<port>/`,
	).Replace(rec.Render())
}

// callOutbound は、応答が得られた場合、本文を読み切って閉じてから返します。
func callOutbound(
	ctx context.Context, t *testing.T, rec *testkit.SpanRecorder, u *upstream, authorization string,
) (*http.Response, error) {
	t.Helper()

	member, err := baggage.NewMember("tenant", "example")
	require.NoError(t, err)
	bag, err := baggage.New(member)
	require.NoError(t, err)
	ctx, end := rec.StartSpan(baggage.ContextWithBaggage(ctx, bag), "request")
	defer end()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL+"/start?"+outboundQuery, nil)
	require.NoError(t, err)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}

	client := NewOutboundHTTPClient(NewHTTPClientTransport(rec.TracerProvider(), observability.NewTextMapPropagator()), true)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(io.Discard, res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	return res, nil
}

func TestOutboundHTTPClientOutput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("307の転送先まで追い秘密を送信先にだけ届けて伝搬する", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusTemporaryRedirect, "/next?"+outboundQuery)

			res, err := callOutbound(context.Background(), t, rec, u, outboundHeader)

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.Equal(t, httpClientRedirectGolden, u.render(t, rec))
			received := u.requests()
			require.Len(t, received, 2)
			for i, traceparent := range []string{"00-T1-1.1-01", "00-T1-1.2-01"} {
				assert.Equal(t, outboundQuery, received[i].URL.RawQuery)
				assert.Equal(t, outboundHeader, received[i].Header.Get("Authorization"))
				assert.Equal(t, traceparent, rec.Relabel(received[i].Header.Get("Traceparent")))
				assert.Equal(t, "tenant=example", received[i].Header.Get("Baggage"))
			}
		})

		t.Run("308の転送先も追う", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusPermanentRedirect, "/next")

			res, err := callOutbound(context.Background(), t, rec, u, outboundHeader)

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.Len(t, u.requests(), 2)
		})

		t.Run("302は追わず転送の応答をそのまま返す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusFound, "/next")

			res, err := callOutbound(context.Background(), t, rec, u, outboundHeader)

			require.NoError(t, err)
			assert.Equal(t, http.StatusFound, res.StatusCode)
			assert.Len(t, u.requests(), 1)
			assert.Equal(t, httpClientNotFollowedGolden, u.render(t, rec))
		})

		t.Run("伝搬を止めればtraceもBaggageも送らずspanは記録する", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusFound, "/next")

			_, err := callOutbound(ContextWithTracePropagation(context.Background(), false), t, rec, u, outboundHeader)

			require.NoError(t, err)
			received := u.requests()
			require.Len(t, received, 1)
			assert.Empty(t, received[0].Header.Get("Traceparent"))
			assert.Empty(t, received[0].Header.Get("Baggage"))
			assert.Equal(t, httpClientNotFollowedGolden, u.render(t, rec))
		})

		t.Run("5xxはspanをエラーにして応答を返す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusServiceUnavailable, "")

			res, err := callOutbound(context.Background(), t, rec, u, outboundHeader)

			require.NoError(t, err)
			assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
			assert.Equal(t, httpClientFailedGolden, u.render(t, rec))
		})

		t.Run("URLの資格情報を送信先にだけ届けspanに載せない", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusFound, "/next")
			u.URL = strings.Replace(u.URL, "http://", "http://user:synthetic-password@", 1)

			_, err := callOutbound(context.Background(), t, rec, u, "")

			require.NoError(t, err)
			assert.Equal(t, httpClientNotFollowedGolden, u.render(t, rec))
			received := u.requests()
			require.Len(t, received, 1)
			user, password, ok := received[0].BasicAuth()
			assert.True(t, ok)
			assert.Equal(t, "user", user)
			assert.Equal(t, "synthetic-password", password)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可した接続からの転送先でもlink_localなら接続しない", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewSpanRecorder(t)
			u := newUpstream(t, http.StatusTemporaryRedirect, "http://169.254.169.254/latest?"+outboundQuery)

			_, err := callOutbound(context.Background(), t, rec, u, outboundHeader)

			require.ErrorIs(t, err, errSSRFBlockedAddress)
			assert.Len(t, u.requests(), 1)
			assert.Equal(t, httpClientBlockedGolden, u.render(t, rec))
		})
	})
}

func TestOutboundHTTPClientMetrics(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("計装のライブラリ自身のメトリクスを global の MeterProvider へ出さない", func(t *testing.T) {
			// global の MeterProvider を差し替えるため、並列にしない。
			t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
			testkit.PreserveGlobalProviders(t)
			metrics := testkit.NewMetricRecorder(t)
			metrics.InstallGlobal(t)
			control, err := otel.Meter("control").Int64Counter("installed")
			require.NoError(t, err)
			control.Add(context.Background(), 1)

			u := newUpstream(t, http.StatusTemporaryRedirect, "/next")
			res, err := callOutbound(context.Background(), t, testkit.NewSpanRecorder(t), u, "")

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.Equal(t,
				"control installed Sum[int64] monotonic=true CumulativeTemporality unit=\"\" desc=\"\"\n  {} value=1\n",
				metrics.Render(t))
		})
	})
}
