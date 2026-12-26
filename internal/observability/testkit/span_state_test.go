package testkit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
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

func TestPreserveGlobalProviders(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼んだテストが終わるとglobalのproviderとpropagatorを元へ戻す", func(t *testing.T) {
			t.Parallel()

			tp, mp := sdktrace.NewTracerProvider(), sdkmetric.NewMeterProvider()
			otel.SetTracerProvider(tp)
			otel.SetMeterProvider(mp)
			otel.SetTextMapPropagator(propagation.Baggage{})

			replaced := t.Run("差し替え", func(t *testing.T) {
				PreserveGlobalProviders(t)
				otel.SetTracerProvider(sdktrace.NewTracerProvider())
				otel.SetMeterProvider(sdkmetric.NewMeterProvider())
				otel.SetTextMapPropagator(propagation.TraceContext{})
			})

			assert.True(t, replaced)
			assert.Same(t, tp, otel.GetTracerProvider())
			assert.Same(t, mp, otel.GetMeterProvider())
			assert.Equal(t, propagation.Baggage{}, otel.GetTextMapPropagator())
		})
	})
}
