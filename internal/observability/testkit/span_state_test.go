package testkit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestSpanStateOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録中のspanは有効かつ記録中を返す", func(t *testing.T) {
			t.Parallel()

			tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
			ctx, span := tp.Tracer("test").Start(context.Background(), "span")
			defer span.End()

			assert.Equal(t, SpanState{Valid: true, Recording: true}, SpanStateOf(ctx))
		})

		t.Run("採取しないspanは有効だが記録中でない", func(t *testing.T) {
			t.Parallel()

			tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))
			ctx, span := tp.Tracer("test").Start(context.Background(), "span")
			defer span.End()

			assert.Equal(t, SpanState{Valid: true}, SpanStateOf(ctx))
		})

		t.Run("spanが無ければどちらも偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, SpanState{}, SpanStateOf(context.Background()))
		})
	})
}

func TestSpanIDsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxのspanのIDを返す", func(t *testing.T) {
			t.Parallel()

			traceID, spanID := SpanIDsOf(trace.ContextWithSpanContext(context.Background(),
				trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})))

			assert.Equal(t, "01000000000000000000000000000000", traceID)
			assert.Equal(t, "0200000000000000", spanID)
		})
	})
}

func TestParentSpanIDOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("spanの無いctxでは空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, ParentSpanIDOf(context.Background()))
		})

		tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
		rootCtx, root := tp.Tracer("test").Start(context.Background(), "root")
		t.Cleanup(func() { root.End() })
		childCtx, child := tp.Tracer("test").Start(rootCtx, "child")
		t.Cleanup(func() { child.End() })

		t.Run("spanに記録された親のIDを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, root.SpanContext().SpanID().String(), ParentSpanIDOf(childCtx))
		})

		t.Run("親の無いspanでは空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, ParentSpanIDOf(rootCtx))
		})
	})
}

func TestBaggageOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxのBaggageをヘッダー表記で返す", func(t *testing.T) {
			t.Parallel()

			ctx := propagation.Baggage{}.Extract(context.Background(), propagation.MapCarrier{"baggage": "key=value"})

			assert.Equal(t, "key=value", BaggageOf(ctx))
			assert.Empty(t, BaggageOf(context.Background()))
		})
	})
}

func TestWithUnsampledSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効だが記録も採取もしない別プロセスのspanを持たせる", func(t *testing.T) {
			t.Parallel()

			ctx := WithUnsampledSpan(context.Background())
			sc := trace.SpanContextFromContext(ctx)

			assert.Equal(t, SpanState{Valid: true}, SpanStateOf(ctx))
			assert.False(t, sc.IsSampled())
			assert.True(t, sc.IsRemote())
		})
	})
}

// TestPreserveGlobalProviders は、OTel の global を差し替えるため直列に実行します。
func TestPreserveGlobalProviders(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("最初に差し替えたテストが終わっても既定値はテスト用の実装へ委譲しない", func(t *testing.T) {
			tp, mp, propagator := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()

			replaced := t.Run("差し替え", func(t *testing.T) {
				t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
				PreserveGlobalProviders(t)
				otel.SetTracerProvider(sdktrace.NewTracerProvider())
				otel.SetMeterProvider(sdkmetric.NewMeterProvider())
				otel.SetTextMapPropagator(propagation.TraceContext{})
			})

			require.True(t, replaced)
			assert.Same(t, tp, otel.GetTracerProvider())
			assert.Same(t, mp, otel.GetMeterProvider())
			assert.Same(t, propagator, otel.GetTextMapPropagator())
			assert.Empty(t, propagator.Fields())
			ctx, span := tp.Tracer("test").Start(context.Background(), "span")
			defer span.End()
			assert.Equal(t, SpanState{}, SpanStateOf(ctx))
		})
	})
}
