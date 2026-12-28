package httpclient_test

import (
	"net/http"
	"testing"

	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/infrastructure/system"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_client_RecordInvalidResponse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2xxの計上を変えずにinvalid_responseを加え、続く要求も通す", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusOK)
			rec := testkit.NewMetricRecorder(t)
			hm, err := otelmetrics.NewHTTPClientMetrics(rec.MeterProvider())
			require.NoError(t, err)
			p := httpclient.DefaultProfile()
			p.Breaker.MinRequests = 1
			c := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				clocktestkit.NewNoopSleeper(t),
				system.NewClock(),
				httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"acct": p}),
				hm,
			)

			for range 2 {
				_, err := c.Do(t.Context(), httpclient.NewRequest(httpclient.MethodGet(), "acct", srv.URL))
				require.NoError(t, err)
				c.RecordInvalidResponse(t.Context(), "acct")
			}

			assert.Equal(t, int32(2), hits.Load())
			rendered := rec.Render(t)
			assert.Regexp(t, ` httpclient\.requests .*\n  \{downstream=STRING:"acct" status_class=STRING:"2xx"\} value=2\n(?:\S|$)`, rendered)
			assert.Regexp(t, ` httpclient\.errors .*\n  \{downstream=STRING:"acct" reason=STRING:"invalid_response"\} value=2\n(?:\S|$)`, rendered)
			assert.NotContains(t, rendered, "httpclient.retries")
		})
	})
}
