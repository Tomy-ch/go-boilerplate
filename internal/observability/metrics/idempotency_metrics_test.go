package metrics_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
)

//go:embed testdata/idempotency_metrics.golden
var idempotencyMetricsGolden string

func TestNewIdempotencyMetrics(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と計上した値が期待値のファイルと一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			rec := testkit.NewMetricRecorder(t)
			im, err := metrics.NewIdempotencyMetrics(rec.MeterProvider())
			require.NoError(t, err)

			im.IncHit(ctx, "PostResources")
			im.IncMiss(ctx, "PostResources")
			im.IncConflict(ctx, "PostResources")
			im.IncFingerprintMismatch(ctx, "")
			im.IncClaimFailure(ctx, "PostResources")
			im.IncCompleteFailure(ctx, "PostResources")
			im.IncExpiredCleanup(ctx, 7)
			im.IncExpiredCleanupFailure(ctx)

			assert.Equal(t, testkit.ExpandModule(idempotencyMetricsGolden), rec.Render(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計装生成に失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			im, err := metrics.NewIdempotencyMetrics(failingMeterProvider{})

			require.ErrorIs(t, err, errMeter)
			assert.Nil(t, im)
		})
	})
}

// newRecordedIdempotencyMetrics は、計上した点を読み出せる IdempotencyMetrics を返します。
func newRecordedIdempotencyMetrics(t *testing.T) (*metrics.IdempotencyMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	im, err := metrics.NewIdempotencyMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return im, rec
}

func TestIdempotencyMetrics_IncHit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.requests へ result=hit と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncHit(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"hit"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncMiss(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.requests へ result=miss と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncMiss(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"miss"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncConflict(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.requests へ result=conflict と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncConflict(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"conflict"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncFingerprintMismatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.requests へ result=fingerprint_mismatch と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncFingerprintMismatch(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"fingerprint_mismatch"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncClaimFailure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.failures へ phase=claim と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncClaimFailure(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.failures
  {operation_id=STRING:"PostResources" phase=STRING:"claim"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncCompleteFailure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.failures へ phase=complete と operation_id を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncCompleteFailure(context.Background(), "PostResources")

			assert.Equal(t, `idempotency.failures
  {operation_id=STRING:"PostResources" phase=STRING:"complete"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncExpiredCleanup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("idempotency.expired_cleanup へ job ラベル付きで削除件数を加算する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncExpiredCleanup(context.Background(), 42)

			assert.Equal(t, `idempotency.expired_cleanup
  {job=STRING:"idempotency_gc"} value=42
`, metrics.RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_IncExpiredCleanupFailure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("専用カウンタへ job=idempotency_gc で計上しper-requestのfailuresへは計上しない", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotencyMetrics(t)

			im.IncExpiredCleanupFailure(context.Background())

			assert.Equal(t, `idempotency.expired_cleanup_failure
  {job=STRING:"idempotency_gc"} value=1
`, metrics.RenderPoints(t, rec))
		})
	})
}
