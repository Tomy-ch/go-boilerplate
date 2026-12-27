package observability

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"go-boilerplate/internal/config"
)

func TestNewTraceExtractor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("obs有効かつスパンありの場合、trace_id/span_idとtrueを返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			obsCfg := config.NewObservabilityConfig(cfg)

			tp := sdktrace.NewTracerProvider()
			tracer := tp.Tracer("test")
			ctx, sp := tracer.Start(context.Background(), "s")
			defer func() { sp.End(); _ = tp.Shutdown(context.Background()) }()

			wantSC := trace.SpanFromContext(ctx).SpanContext()
			traceID, spanID, ok := NewTraceExtractor(obsCfg)(ctx)

			assert.True(t, ok)
			assert.Equal(t, wantSC.TraceID().String(), traceID)
			assert.Equal(t, wantSC.SpanID().String(), spanID)
		})

		t.Run("obs有効だがスパン無しの場合、空とfalseを返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			obsCfg := config.NewObservabilityConfig(cfg)

			traceID, spanID, ok := NewTraceExtractor(obsCfg)(context.Background())

			assert.False(t, ok)
			assert.Empty(t, traceID)
			assert.Empty(t, spanID)
		})

		t.Run("obs無効の場合、スパンありでも空とfalseを返す", func(t *testing.T) {
			t.Parallel()

			obsCfg := &config.ObservabilityConfig{}

			tp := sdktrace.NewTracerProvider()
			tracer := tp.Tracer("test")
			ctx, sp := tracer.Start(context.Background(), "s")
			defer func() { sp.End(); _ = tp.Shutdown(context.Background()) }()

			traceID, spanID, ok := NewTraceExtractor(obsCfg)(ctx)

			assert.False(t, ok)
			assert.Empty(t, traceID)
			assert.Empty(t, spanID)
		})
	})
}

func TestSpanIDFromContext(t *testing.T) {
	t.Parallel()

	traceID, spanID := trace.TraceID{1}, trace.SpanID{2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録中のspanならSpanIDを返す", func(t *testing.T) {
			t.Parallel()

			tp, _ := NewRecordingTracerProvider(t)
			ctx, span := tp.Tracer("test").Start(context.Background(), "op")
			defer span.End()

			assert.Equal(t, span.SpanContext().SpanID().String(), SpanIDFromContext(ctx))
		})

		t.Run("採取しない有効なspanでもSpanIDを返す", func(t *testing.T) {
			t.Parallel()

			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(
				trace.SpanContextConfig{TraceID: traceID, SpanID: spanID},
			))

			assert.Equal(t, "0200000000000000", SpanIDFromContext(ctx))
		})

		t.Run("spanが無ければ空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, SpanIDFromContext(context.Background()))
		})

		t.Run("TraceIDだけなら空文字を返す", func(t *testing.T) {
			t.Parallel()

			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(
				trace.SpanContextConfig{TraceID: traceID},
			))

			assert.Empty(t, SpanIDFromContext(ctx))
		})

		t.Run("SpanIDだけなら空文字を返す", func(t *testing.T) {
			t.Parallel()

			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(
				trace.SpanContextConfig{SpanID: spanID},
			))

			assert.Empty(t, SpanIDFromContext(ctx))
		})
	})
}
