package observability

import (
	"context"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestLayerTracer_Start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("funcNameが設定済みなら、その名前でspanを開始する", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := LayerTracer{tracer: tp.Tracer("test"), layer: Usecase, pkgName: "pkg", funcName: "Fn"}

			_, end := lt.Start(context.Background())
			end()

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "usecase.pkg.Fn", spans[0].Name())
		})

		t.Run("funcNameが空なら、呼び出し元の関数名でspanを開始する", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := LayerTracer{tracer: tp.Tracer("test"), layer: Usecase, pkgName: "pkg"}

			startFromNamedCaller(lt)

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "usecase.pkg.startFromNamedCaller", spans[0].Name())
		})

		t.Run("開始の指定をspanへ渡す", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)

			_, end := NewTracerFactory(tp).Usecase().Start(context.Background(), trace.WithSpanKind(trace.SpanKindProducer))
			end()

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, trace.SpanKindProducer, spans[0].SpanKind())
		})
	})
}

func TestLayerTracer_StartNamed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しごとに渡した名前と開始の指定で親の下にspanを開始する", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := LayerTracer{tracer: tp.Tracer("test"), layer: Controller, pkgName: "pkg", funcName: "Fixed"}
			parentCtx, parent := tp.Tracer("test").Start(context.Background(), "parent")
			defer parent.End()

			ctx, endFirst := lt.StartNamed(parentCtx, "First", trace.WithSpanKind(trace.SpanKindProducer))
			assert.Empty(t, recorded())
			endFirst()
			_, endSecond := lt.StartNamed(parentCtx, "Second")
			endSecond()

			spans := recorded()
			require.Len(t, spans, 2)
			assert.Equal(t, "controller.pkg.First", spans[0].Name())
			assert.Equal(t, trace.SpanKindProducer, spans[0].SpanKind())
			assert.Equal(t, parent.SpanContext(), spans[0].Parent())
			assert.Equal(t, spans[0].SpanContext(), trace.SpanContextFromContext(ctx))
			assert.Equal(t, "controller.pkg.Second", spans[1].Name())
			assert.Equal(t, trace.SpanKindInternal, spans[1].SpanKind())
		})
	})
}

func startFromNamedCaller(lt LayerTracer) {
	_, end := lt.Start(context.Background())
	end()
}

func startLinkFromNamedCaller(ctx context.Context, lt LayerTracer, carrier map[string]string) {
	_, end := lt.StartWithLink(ctx, carrier, trace.WithSpanKind(trace.SpanKindConsumer))
	end()
}

func TestRunWithSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親の下の、引数の名前のspanの中で関数を実行し、値と同じspanのContextを返す", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := NewTracerFactory(tp).Controller()
			parentCtx, parent := tp.Tracer("test").Start(context.Background(), "parent")
			defer parent.End()

			var inner trace.SpanContext
			ctx, v, err := RunWithSpan(
				parentCtx, lt, Usecase, "pkg", "Func",
				func(ctx context.Context) (string, error) {
					assert.Empty(t, recorded())
					inner = trace.SpanContextFromContext(ctx)

					return "ok", nil
				},
			)

			require.NoError(t, err)
			assert.Equal(t, "ok", v)
			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "usecase.pkg.Func", spans[0].Name())
			assert.Equal(t, parent.SpanContext(), spans[0].Parent())
			assert.Equal(t, spans[0].SpanContext(), inner)
			assert.Equal(t, spans[0].SpanContext(), trace.SpanContextFromContext(ctx))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関数がエラーを返せば、ゼロ値とエラーを返しspanには記録しない", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			errFailure := xerrors.New("failure")

			ctx, v, err := RunWithSpan(
				context.Background(), NewTracerFactory(tp).Usecase(), Usecase, "pkg", "Func",
				func(context.Context) (string, error) { return "partial", errFailure },
			)

			require.ErrorIs(t, err, errFailure)
			assert.Same(t, errFailure, err)
			assert.Empty(t, v)
			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, spans[0].SpanContext(), trace.SpanContextFromContext(ctx))
			assert.Empty(t, spans[0].Events())
			assert.Equal(t, sdktrace.Status{}, spans[0].Status())
		})

		t.Run("関数がpanicすれば、eventを足さずにspanを終了しpanicを伝える", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)

			assert.PanicsWithValue(t, "boom", func() {
				_, _, _ = RunWithSpan(
					context.Background(), NewTracerFactory(tp).Usecase(), Usecase, "pkg", "Func",
					func(context.Context) (string, error) { panic("boom") },
				)
			})

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Empty(t, spans[0].Events())
		})
	})
}

func TestLayerTracer_startSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親が無ければ根のspanを開始し、終了関数を呼ぶまで終えない", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)

			ctx, end := LayerTracer{tracer: tp.Tracer("test")}.startSpan(context.Background(), "op")
			assert.Empty(t, recorded())
			end()

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "op", spans[0].Name())
			assert.Equal(t, spans[0].SpanContext(), trace.SpanContextFromContext(ctx))
			assert.False(t, spans[0].Parent().IsValid())
		})

		t.Run("親があれば、そのspanの子を開始する", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			parentCtx, parent := tp.Tracer("test").Start(context.Background(), "parent")
			defer parent.End()

			_, end := LayerTracer{tracer: tp.Tracer("test")}.startSpan(parentCtx, "child")
			end()

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, parent.SpanContext(), spans[0].Parent())
			assert.Equal(t, parent.SpanContext().TraceID(), spans[0].SpanContext().TraceID())
			assert.NotEqual(t, parent.SpanContext().SpanID(), spans[0].SpanContext().SpanID())
		})
	})
}

func Test_spanName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("layer.pkg.func形式の名前を組み立てる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "usecase.user.CreateUser", spanName(Usecase, "user", "CreateUser"))
		})
	})
}

func TestLayerTracer_StartWithLink(t *testing.T) {
	t.Parallel()

	// 起点となる trace の識別子。W3C の traceparent 形式（version-traceid-spanid-flags）。
	const originTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const originSpanID = "00f067aa0ba902b7"
	const originCarrier = "00-" + originTraceID + "-" + originSpanID + "-01"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("carrier が指す trace への link を持つ span を開く", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := NewTracerFactory(tp).Controller()

			startLinkFromNamedCaller(context.Background(), lt, map[string]string{"traceparent": originCarrier})

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "controller.observability.startLinkFromNamedCaller", spans[0].Name())
			assert.Equal(t, trace.SpanKindConsumer, spans[0].SpanKind())
			require.Len(t, spans[0].Links(), 1, "起点 trace への link が 1 本張られること")
			assert.Equal(t, originTraceID, spans[0].Links()[0].SpanContext.TraceID().String())
			assert.Equal(t, originSpanID, spans[0].Links()[0].SpanContext.SpanID().String())
		})

		t.Run("link を張っても親は呼び出し側の trace のまま", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := NewTracerFactory(tp).Controller()

			parentCtx, endParent := lt.Start(context.Background())
			_, endChild := lt.StartWithLink(parentCtx, map[string]string{"traceparent": originCarrier})
			endChild()
			endParent()

			spans := recorded()
			require.Len(t, spans, 2)
			assert.NotEqual(t, originTraceID, spans[0].SpanContext().TraceID().String())
			assert.Equal(t, spans[1].SpanContext(), spans[0].Parent())
		})

		t.Run("carrier が空なら link 無しの span を開く", func(t *testing.T) {
			t.Parallel()

			tp, recorded := NewRecordingTracerProvider(t)
			lt := NewTracerFactory(tp).Controller()

			_, endSpan := lt.StartWithLink(context.Background(), map[string]string{"traceparent": ""})
			endSpan()

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Empty(t, spans[0].Links(), "伝搬が途切れた event は link 無しで済ませること")
		})
	})
}

func Test_linkFromCarrier(t *testing.T) {
	t.Parallel()

	const originCarrier = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("carrier の trace context を link に変える", func(t *testing.T) {
			t.Parallel()

			link, ok := linkFromCarrier(map[string]string{"traceparent": originCarrier})

			require.True(t, ok)
			assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", link.SpanContext.TraceID().String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("carrier が無ければ link を作らない", func(t *testing.T) {
			t.Parallel()

			_, ok := linkFromCarrier(nil)
			assert.False(t, ok)
		})

		t.Run("traceparent が空なら link を作らない", func(t *testing.T) {
			t.Parallel()

			_, ok := linkFromCarrier(map[string]string{"traceparent": ""})
			assert.False(t, ok)
		})

		t.Run("traceparent の形が崩れていれば link を作らない", func(t *testing.T) {
			t.Parallel()

			_, ok := linkFromCarrier(map[string]string{"traceparent": "garbage"})
			assert.False(t, ok)
		})
	})
}
