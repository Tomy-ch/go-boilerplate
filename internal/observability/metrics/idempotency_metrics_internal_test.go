package metrics

import (
	"context"
	"testing"

	"go-boilerplate/internal/observability/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRecordedIdempotency は、計上した点を読み出せる IdempotencyMetrics を返します。
func newRecordedIdempotency(t *testing.T) (*IdempotencyMetrics, *testkit.MetricRecorder) {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	im, err := NewIdempotencyMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return im, rec
}

func Test_normalizeOperationID(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非空の operationID はそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "CreateUser", normalizeOperationID("CreateUser"))
		})

		t.Run("空の operationID は unknown へ丸める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "unknown", normalizeOperationID(""))
		})
	})
}

func TestIdempotencyMetrics_incRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("requests カウンタへ operation_id と result を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incRequest(context.Background(), "PostResources", "hit")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"hit"} value=1
`, RenderPoints(t, rec))
		})

		t.Run("空の operationID は unknown へ丸めて計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incRequest(context.Background(), "", "miss")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"unknown" result=STRING:"miss"} value=1
`, RenderPoints(t, rec))
		})

		t.Run("result が異なれば別系列として計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incRequest(context.Background(), "PostResources", "hit")
			im.incRequest(context.Background(), "PostResources", "miss")

			assert.Equal(t, `idempotency.requests
  {operation_id=STRING:"PostResources" result=STRING:"hit"} value=1
  {operation_id=STRING:"PostResources" result=STRING:"miss"} value=1
`, RenderPoints(t, rec))
		})
	})
}

func TestIdempotencyMetrics_incFailure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("failures カウンタへ operation_id と phase を付与して計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incFailure(context.Background(), "PostResources", "claim")

			assert.Equal(t, `idempotency.failures
  {operation_id=STRING:"PostResources" phase=STRING:"claim"} value=1
`, RenderPoints(t, rec))
		})

		t.Run("空の operationID は unknown へ丸めて計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incFailure(context.Background(), "", "complete")

			assert.Equal(t, `idempotency.failures
  {operation_id=STRING:"unknown" phase=STRING:"complete"} value=1
`, RenderPoints(t, rec))
		})

		t.Run("phase が異なれば別系列として計上する", func(t *testing.T) {
			t.Parallel()

			im, rec := newRecordedIdempotency(t)

			im.incFailure(context.Background(), "PostResources", "claim")
			im.incFailure(context.Background(), "PostResources", "complete")

			assert.Equal(t, `idempotency.failures
  {operation_id=STRING:"PostResources" phase=STRING:"claim"} value=1
  {operation_id=STRING:"PostResources" phase=STRING:"complete"} value=1
`, RenderPoints(t, rec))
		})
	})
}
