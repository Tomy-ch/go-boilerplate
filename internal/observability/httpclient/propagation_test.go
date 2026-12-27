package httpclient

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestContextWithTracePropagation(t *testing.T) {
	t.Parallel()

	prop := conditionalPropagator{inner: propagation.TraceContext{}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("trueを設定するとtraceparentが注入される", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithTracePropagation(newSampledContext(), true)
			carrier := propagation.MapCarrier{}

			prop.Inject(ctx, carrier)

			assert.NotEmpty(t, carrier.Get("traceparent"))
		})

		t.Run("falseを設定するとtraceparentの注入が抑止される", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithTracePropagation(newSampledContext(), false)
			carrier := propagation.MapCarrier{}

			prop.Inject(ctx, carrier)

			assert.Empty(t, carrier.Get("traceparent"))
		})

		t.Run("元のctxは変更されず未設定のまま残る", func(t *testing.T) {
			t.Parallel()

			base := newSampledContext()
			_ = ContextWithTracePropagation(base, false)

			carrier := propagation.MapCarrier{}
			prop.Inject(base, carrier)

			assert.NotEmpty(t, carrier.Get("traceparent"))
		})
	})
}

func newSampledContext() context.Context {
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
		SpanID:     trace.SpanID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		TraceFlags: trace.FlagsSampled,
	})
	return trace.ContextWithSpanContext(context.Background(), sc)
}

func Test_conditionalPropagator_Inject(t *testing.T) {
	t.Parallel()

	prop := conditionalPropagator{inner: propagation.TraceContext{}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグ未設定なら通常どおり伝搬する", func(t *testing.T) {
			t.Parallel()

			carrier := propagation.MapCarrier{}
			prop.Inject(newSampledContext(), carrier)
			assert.NotEmpty(t, carrier.Get("traceparent"))
		})

		t.Run("伝搬有効フラグでは伝搬する", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithTracePropagation(newSampledContext(), true)
			carrier := propagation.MapCarrier{}
			prop.Inject(ctx, carrier)
			assert.NotEmpty(t, carrier.Get("traceparent"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("伝搬無効フラグでは外部へ注入しない", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithTracePropagation(newSampledContext(), false)
			carrier := propagation.MapCarrier{}
			prop.Inject(ctx, carrier)
			assert.Empty(t, carrier.Get("traceparent"))
		})
	})
}

func Test_conditionalPropagator_Extract(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("内側 propagator へ委譲し trace context を復元する", func(t *testing.T) {
			t.Parallel()

			// 内側と同じ propagator で carrier を作り、Extract が委譲されていることを確認する。
			carrier := propagation.MapCarrier{}
			propagation.TraceContext{}.Inject(newSampledContext(), carrier)

			got := conditionalPropagator{inner: propagation.TraceContext{}}.Extract(context.Background(), carrier)

			sc := trace.SpanContextFromContext(got)
			assert.True(t, sc.IsValid())
			want := trace.SpanContextFromContext(newSampledContext())
			assert.Equal(t, want.TraceID().String(), sc.TraceID().String())
			assert.Equal(t, want.SpanID().String(), sc.SpanID().String())
		})
	})
}

func Test_conditionalPropagator_Fields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("内側 propagator のキー集合を委譲する", func(t *testing.T) {
			t.Parallel()

			prop := conditionalPropagator{inner: propagation.TraceContext{}}

			assert.Equal(t, propagation.TraceContext{}.Fields(), prop.Fields())
		})
	})
}
