package metrics

import (
	"context"
	"regexp"
	"testing"

	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var metricHeaderRe = regexp.MustCompile(`(?m)^\S+ (\S+) .*$`)

var histogramPointRe = regexp.MustCompile(
	`(?m)^(  \{.*\} count=\d+) bounds=\[[^\]]*\] (sum=\S+ min=\S+ max=\S+) buckets=\[[^\]]*\]$`,
)

// RenderPoints は、計上した点を、計装名とその下の属性・値の並びで返します。
// 種類・単位・説明と histogram の区間は含みません。
func RenderPoints(t *testing.T, rec *testkit.MetricRecorder) string {
	t.Helper()

	return histogramPointRe.ReplaceAllString(metricHeaderRe.ReplaceAllString(rec.Render(t), "$1"), "$1 $2")
}

func TestRenderPoints(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間に似た文字列が属性の値にあっても、値はそのまま残す", func(t *testing.T) {
			t.Parallel()

			rec := testkit.NewMetricRecorder(t)
			hm, err := NewHTTPClientMetrics(rec.MeterProvider())
			require.NoError(t, err)

			hm.RecordRetry(context.Background(), "outbox bounds=[1] buckets=[2]")
			hm.RecordLatencyMs(context.Background(), "outbox bounds=[1] buckets=[2]", 12.5)
			hm.RecordLatencyMs(context.Background(), "outbox bounds=[1] buckets=[2]", 7.5)

			assert.Equal(t, `httpclient.request_latency_ms
  {downstream=STRING:"outbox bounds=[1] buckets=[2]"} count=2 sum=20 min=7.5 max=12.5
httpclient.retries
  {downstream=STRING:"outbox bounds=[1] buckets=[2]"} value=1
`, RenderPoints(t, rec))
		})
	})
}
