package testkit

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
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

// SpanIDsOf は、ctx が持つ span の TraceID と SpanID を 16 進表記で返します。
func SpanIDsOf(ctx context.Context) (string, string) {
	sc := trace.SpanContextFromContext(ctx)

	return sc.TraceID().String(), sc.SpanID().String()
}

// ParentSpanIDOf は、ctx が持つ span に記録された親の SpanID を 16 進表記で返します。
// 親が無いとき、または span が記録中でなく親を読めないときは空文字を返します。
func ParentSpanIDOf(ctx context.Context) string {
	span, ok := trace.SpanFromContext(ctx).(sdktrace.ReadOnlySpan)
	if !ok || !span.Parent().IsValid() {
		return ""
	}

	return span.Parent().SpanID().String()
}

// BaggageOf は、ctx が持つ Baggage を W3C のヘッダー表記で返します。
func BaggageOf(ctx context.Context) string { return baggage.FromContext(ctx).String() }

// WithUnsampledSpan は、有効だが採取しないと決まった、別プロセスの span を持つ Context を返します。
func WithUnsampledSpan(ctx context.Context) context.Context {
	return trace.ContextWithRemoteSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1},
	}))
}

// PreserveGlobalProviders は、OTel の global に据えた provider と propagator を、テスト終了時に呼び出し時点の値へ戻します。
// 差し替え前の既定値から取得した tracer や meter は no-op に固定され、後で登録した provider へは切り替わりません。
// global は process で 1 つなので、これを使うテストは並列に走らせられません。
func PreserveGlobalProviders(t *testing.T) {
	t.Helper()

	tp, mp, propagator := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()

	// OTel の既定値は、最初に差し替えた相手へ以後ずっと委譲する。先に no-op を据え、
	// 戻した後の既定値がテスト用の provider や propagator へ委譲しないようにする。
	otel.SetTracerProvider(tracenoop.NewTracerProvider())
	otel.SetMeterProvider(metricnoop.NewMeterProvider())
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

	t.Cleanup(func() {
		otel.SetTracerProvider(tp)
		otel.SetMeterProvider(mp)
		otel.SetTextMapPropagator(propagator)
	})
}
