package testkit

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	recorderTracerName = "testkit"
	outsideMark        = "outside"
	unlimitedCount     = -1
)

// SpanRecorder は、開始した span を開始順に保持する記録器です。
type SpanRecorder struct {
	provider *sdktrace.TracerProvider

	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

type spanKey struct {
	trace trace.TraceID
	span  trace.SpanID
}

type spanLabels struct {
	traces map[trace.TraceID]string
	spans  map[spanKey]string
}

// NewSpanRecorder は、テスト終了時に停止する SpanRecorder を返します。
// 親の無い span は必ず採取し、親のある span は親の採取の判断に従います。
func NewSpanRecorder(t *testing.T) *SpanRecorder {
	t.Helper()

	r := &SpanRecorder{}
	r.provider = sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
		sdktrace.WithSpanProcessor(r),
		sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{
			AttributeValueLengthLimit:   unlimitedLength,
			AttributeCountLimit:         unlimitedCount,
			EventCountLimit:             unlimitedCount,
			LinkCountLimit:              unlimitedCount,
			AttributePerEventCountLimit: unlimitedCount,
			AttributePerLinkCountLimit:  unlimitedCount,
		}),
	)
	t.Cleanup(func() { require.NoError(t, r.provider.Shutdown(context.Background())) })

	return r
}

// TracerProvider は、計装へ注入する TracerProvider を返します。
func (r *SpanRecorder) TracerProvider() *sdktrace.TracerProvider { return r.provider }

// InstallGlobal は、この記録器と propagator を OTel の global に据え、テスト終了時に元へ戻します。
// 並列実行の制約は PreserveGlobalProviders と同じです。
func (r *SpanRecorder) InstallGlobal(t *testing.T, propagator propagation.TextMapPropagator) {
	t.Helper()

	PreserveGlobalProviders(t)
	otel.SetTracerProvider(r.provider)
	otel.SetTextMapPropagator(propagator)
}

// StartSpan は、ctx の span を親とする span を開始し、それを持つ Context と終了関数を返します。
func (r *SpanRecorder) StartSpan(ctx context.Context, name string) (context.Context, func()) {
	ctx, span := r.provider.Tracer(recorderTracerName).Start(ctx, name)

	return ctx, func() { span.End() }
}

// OnStart は、開始した span を保持します。
func (r *SpanRecorder) OnStart(_ context.Context, s sdktrace.ReadWriteSpan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.spans = append(r.spans, s)
}

// OnEnd は、保持した span を変更せずに戻ります。
func (*SpanRecorder) OnEnd(sdktrace.ReadOnlySpan) {
	// OnStart で保持した span が終了後の値も返すため、ここで受け取るものはありません。
}

// Shutdown は、保持した span を変更せずに戻ります。
func (*SpanRecorder) Shutdown(context.Context) error { return nil }

// ForceFlush は、保持した span を変更せずに戻ります。
func (*SpanRecorder) ForceFlush(context.Context) error { return nil }

// Render は、保持した span を開始順に描画します。
// ID は、trace なら現れた順（T1）、span なら親子の位置（1.2 は 1 の 2 番目の子）の名前で表します。
// 記録に無い span を指す親と link は outside と元の SpanID、終了していない span は unfinished と描画します。
func (r *SpanRecorder) Render() string {
	spans := r.snapshot()
	labels := labelSpans(spans)

	var b strings.Builder
	for _, s := range spans {
		b.WriteString(renderSpan(s, labels))
	}

	return b.String()
}

// Relabel は、text に現れる記録済みの TraceID と SpanID を、Render と同じ名前に置き換えます。
// 複数の記録済みの trace に現れる SpanID は置き換えません。
func (r *SpanRecorder) Relabel(text string) string {
	labels := labelSpans(r.snapshot())

	pairs := make([]string, 0, len(labels.traces)+len(labels.spans))
	for id, label := range labels.traces {
		pairs = append(pairs, id.String(), label)
	}
	owners := make(map[trace.SpanID]int, len(labels.spans))
	for key := range labels.spans {
		owners[key.span]++
	}
	for key, label := range labels.spans {
		if owners[key.span] == 1 {
			pairs = append(pairs, key.span.String(), label)
		}
	}

	return strings.NewReplacer(pairs...).Replace(text)
}

func (r *SpanRecorder) snapshot() []sdktrace.ReadOnlySpan {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.spans)
}

func spanKeyOf(sc trace.SpanContext) spanKey {
	return spanKey{trace: sc.TraceID(), span: sc.SpanID()}
}

func labelSpans(spans []sdktrace.ReadOnlySpan) spanLabels {
	labels := spanLabels{
		traces: make(map[trace.TraceID]string),
		spans:  make(map[spanKey]string),
	}
	children := make(map[string]int)

	for _, s := range spans {
		sc := s.SpanContext()
		if _, ok := labels.traces[sc.TraceID()]; !ok {
			labels.traces[sc.TraceID()] = fmt.Sprintf("T%d", len(labels.traces)+1)
		}

		prefix := ""
		if parent, ok := labels.spans[spanKeyOf(s.Parent())]; ok {
			prefix = parent + "."
		}
		children[prefix]++
		labels.spans[spanKeyOf(sc)] = fmt.Sprintf("%s%d", prefix, children[prefix])
	}

	return labels
}

func (l spanLabels) name(sc trace.SpanContext) string {
	if !sc.IsValid() {
		return "none"
	}
	label, ok := l.spans[spanKeyOf(sc)]
	if !ok {
		return fmt.Sprintf("%s:%s remote=%t", outsideMark, sc.SpanID(), sc.IsRemote())
	}

	return label
}

func renderSpan(s sdktrace.ReadOnlySpan, labels spanLabels) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %q kind=%s status=%s:%q scope=%q trace=%s parent=%s",
		labels.name(s.SpanContext()), s.Name(), s.SpanKind(), s.Status().Code, s.Status().Description,
		s.InstrumentationScope().Name, labels.traces[s.SpanContext().TraceID()], labels.name(s.Parent()))
	if s.EndTime().IsZero() {
		b.WriteString(" unfinished")
	}
	b.WriteString("\n")

	b.WriteString(renderAttributeLines(s.Attributes(), "  "))
	for _, e := range s.Events() {
		fmt.Fprintf(&b, "  event %q\n", e.Name)
		b.WriteString(renderAttributeLines(e.Attributes, "    "))
	}
	for _, l := range s.Links() {
		fmt.Fprintf(&b, "  link %s\n", labels.name(l.SpanContext))
		b.WriteString(renderAttributeLines(l.Attributes, "    "))
	}

	return b.String()
}

// SDK は属性の順序を保証しないため、比較用の出力ではキー順にそろえます。
func renderAttributeLines(attrs []attribute.KeyValue, indent string) string {
	sorted := slices.SortedStableFunc(slices.Values(attrs), func(a, b attribute.KeyValue) int {
		return strings.Compare(string(a.Key), string(b.Key))
	})

	var b strings.Builder
	for _, a := range sorted {
		fmt.Fprintf(&b, "%s%s\n", indent, renderAttributes([]attribute.KeyValue{a}))
	}

	return b.String()
}
