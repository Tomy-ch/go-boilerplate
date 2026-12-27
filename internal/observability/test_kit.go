package observability

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	tracer              = "noop-tracer"
	layer     layerName = "noop-layer"
	pkg                 = "noop-pkg"
	span                = "noop-span"
	unlimited           = -1
)

// spanRecorder は、終了した span をそのまま保持する同期 exporter です。
type spanRecorder struct {
	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

// NewNoopTracerFactory は、テスト用に TracerFactory を無効化して返します。
func NewNoopTracerFactory(t *testing.T) TracerFactory {
	t.Helper()

	tp := noop.NewTracerProvider()
	return NewTracerFactory(tp)
}

// NewMockControllerLayerTracer は、テスト用のコントローラーレイヤートレーサーを生成します。
func NewMockControllerLayerTracer(t *testing.T) LayerTracer {
	t.Helper()
	tf := NewNoopTracerFactory(t)
	return tf.Controller()
}

// NewMockUsecaseLayerTracer は、テスト用のユースケースレイヤートレーサーを生成します。
func NewMockUsecaseLayerTracer(t *testing.T) LayerTracer {
	t.Helper()
	tf := NewNoopTracerFactory(t)
	return tf.Usecase()
}

// NewMockInfraLayerTracer は、テスト用のインフラレイヤートレーサーを生成します。
func NewMockInfraLayerTracer(t *testing.T) LayerTracer {
	t.Helper()
	tf := NewNoopTracerFactory(t)
	return tf.Infra()
}

// NewNoopLayerTracer は、テスト用に LayerTracer を無効化して返します。
func NewNoopLayerTracer(t *testing.T) LayerTracer {
	t.Helper()
	return LayerTracer{
		tracer:  noop.NewTracerProvider().Tracer(tracer),
		layer:   layer,
		pkgName: pkg,
	}
}

// NewNoopHTTPClientTransport は、テスト用に no-op TracerProvider と実 propagator から HTTPClientTransport を
// 生成します。SSRF ガードは無効化（loopback/httptest 宛てを許可）します。
func NewNoopHTTPClientTransport(t *testing.T) *HTTPClientTransport {
	t.Helper()
	return newHTTPClientTransport(noop.NewTracerProvider(), NewTextMapPropagator(), permissiveDialControl)
}

// NewGuardedHTTPClientTransport は、テスト用に no-op TracerProvider と実 propagator から
// HTTPClientTransport を生成します。NewNoopHTTPClientTransport と違い SSRF ガードは有効なままなので、
// private 網宛ての可否そのものを検証する用途に使います。
func NewGuardedHTTPClientTransport(t *testing.T) *HTTPClientTransport {
	t.Helper()
	return NewHTTPClientTransport(noop.NewTracerProvider(), NewTextMapPropagator())
}

// NewStubSpanContext は、テスト用のスタブSpanコンテキストを返します。
func NewStubSpanContext(t *testing.T) (context.Context, func()) {
	t.Helper()

	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	tr := tp.Tracer(tracer)

	ctx, span := tr.Start(context.Background(), span)

	return ctx, func() {
		span.End()
		_ = tp.Shutdown(context.Background())
	}
}

func (r *spanRecorder) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.spans = append(r.spans, spans...)
	return nil
}

func (r *spanRecorder) Shutdown(context.Context) error { return nil }

// NewRecordingTracerProvider は、終了した span を保持する TracerProvider と、保持した span を返す関数を返します。
// 計装が span の属性に何を載せたかをテストで検証するためのもので、テスト終了時に provider を停止します。
func NewRecordingTracerProvider(t *testing.T) (trace.TracerProvider, func() []sdktrace.ReadOnlySpan) {
	t.Helper()

	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
		sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{
			AttributeValueLengthLimit:   unlimited,
			AttributeCountLimit:         unlimited,
			EventCountLimit:             unlimited,
			LinkCountLimit:              unlimited,
			AttributePerEventCountLimit: unlimited,
			AttributePerLinkCountLimit:  unlimited,
		}),
		sdktrace.WithSyncer(rec),
	)
	t.Cleanup(func() { require.NoError(t, tp.Shutdown(context.Background())) })

	return tp, func() []sdktrace.ReadOnlySpan {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return append([]sdktrace.ReadOnlySpan(nil), rec.spans...)
	}
}

// NewRecordingTracerFactory は、記録した span を読み戻せる TracerFactory と、その span を返す関数を返します。
func NewRecordingTracerFactory(t *testing.T) (TracerFactory, func() []sdktrace.ReadOnlySpan) {
	t.Helper()

	tp, recorded := NewRecordingTracerProvider(t)

	return NewTracerFactory(tp), recorded
}

// InstallRecordingTracerProvider は、NewRecordingTracerProvider の provider をプロセス全体の既定（otel の global）に
// 据え、テスト終了時に元へ戻します。global の provider から tracer を得る計装（HTTP の OTel ミドルウェアなど）が
// span に何を載せたかを、その計装自身を通して検証するために使います。
func InstallRecordingTracerProvider(t *testing.T) func() []sdktrace.ReadOnlySpan {
	t.Helper()

	tp, recorded := NewRecordingTracerProvider(t)
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	return recorded
}

// SpanAttributeValues は、属性 filterKey が filterValue に一致する span について、その全属性の値を文字列で返します。
// 計装が span に載せた値の中に特定の文字列（資格情報など）が無いことを表明するために使います。
func SpanAttributeValues(spans []sdktrace.ReadOnlySpan, filterKey, filterValue string) []string {
	var values []string
	for _, span := range spans {
		if !hasAttribute(span, filterKey, filterValue) {
			continue
		}
		for _, attr := range span.Attributes() {
			values = append(values, attr.Value.AsString())
		}
	}
	return values
}

// hasAttribute は、span が key に value を持つかを返します。
func hasAttribute(span sdktrace.ReadOnlySpan, key, value string) bool {
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key && attr.Value.AsString() == value {
			return true
		}
	}
	return false
}
