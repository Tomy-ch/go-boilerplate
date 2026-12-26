package testkit

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

// SpanState は、ctx が持つ span の状態です。
type SpanState struct {
	// Valid は、有効な TraceID と SpanID を持つかを表します。
	Valid bool
	// Recording は、属性や event を記録中かを表します。
	Recording bool
}

// SpanStateOf は、ctx が持つ span の状態を返します。
func SpanStateOf(ctx context.Context) SpanState {
	span := trace.SpanFromContext(ctx)

	return SpanState{Valid: span.SpanContext().IsValid(), Recording: span.IsRecording()}
}

// PreserveGlobalProviders は、OTel の global に据えた provider と propagator を、テスト終了時に呼び出し時点の値へ戻します。
// global は process で 1 つなので、これを使うテストは並列に走らせられません。
func PreserveGlobalProviders(t *testing.T) {
	t.Helper()

	tp, mp, propagator := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(tp)
		otel.SetMeterProvider(mp)
		otel.SetTextMapPropagator(propagator)
	})
}
