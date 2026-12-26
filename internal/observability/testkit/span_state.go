package testkit

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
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
