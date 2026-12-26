package testkit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const lonelySpan = "1 \"lonely\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=none\n"

// record は、名前が name の span を 1 つ開始して終了します。
func record(ctx context.Context, rec *SpanRecorder, name string) context.Context {
	ctx, end := rec.StartSpan(ctx, name)
	end()

	return ctx
}

func TestNewSpanRecorder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も開始していなければ空の描画になる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, NewSpanRecorder(t).Render())
		})

		t.Run("採取しない親の下のspanは記録しない", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			ctx := record(WithUnsampledSpan(context.Background()), rec, "child")

			assert.Equal(t, SpanState{Valid: true}, SpanStateOf(ctx))
			assert.Empty(t, rec.Render())
		})
	})
}

func TestSpanRecorder_TracerProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返したTracerProviderのspanが描画に現れる", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			_, span := rec.TracerProvider().Tracer("scope").Start(context.Background(), "hello")
			span.End()

			assert.Contains(t, rec.Render(), `"hello" kind=internal status=Unset:"" scope="scope"`)
		})
	})
}

// TestSpanRecorder_InstallGlobal は、OTel の global を差し替えるため直列に実行します。
func TestSpanRecorder_InstallGlobal(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("テストの間だけglobalの計装を記録し渡したpropagatorで伝搬する", func(t *testing.T) {
			tp, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()

			installed := t.Run("据え付け", func(t *testing.T) {
				t.Setenv("OTEL_TRACES_SAMPLER", "always_off")
				rec := NewSpanRecorder(t)
				rec.InstallGlobal(t, propagation.TraceContext{})
				_, span := otel.Tracer("testkit").Start(context.Background(), "lonely")
				span.End()

				assert.Equal(t, lonelySpan, rec.Render())
				assert.Equal(t, propagation.TraceContext{}, otel.GetTextMapPropagator())
			})

			require.True(t, installed)
			assert.Same(t, tp, otel.GetTracerProvider())
			assert.Same(t, propagator, otel.GetTextMapPropagator())
		})
	})
}

func TestSpanRecorder_StartSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終了関数を呼ぶまで記録中のspanを持つContextを返す", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			ctx, end := rec.StartSpan(context.Background(), "lonely")

			assert.Equal(t, SpanState{Valid: true, Recording: true}, SpanStateOf(ctx))
			end()
			assert.Equal(t, SpanState{Valid: true}, SpanStateOf(ctx))
			assert.Equal(t, lonelySpan, rec.Render())
		})
	})
}

func TestSpanRecorder_OnStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終了の順によらず開始した順に保持する", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			_, endFirst := rec.StartSpan(context.Background(), "first")
			_, endSecond := rec.StartSpan(context.Background(), "second")
			endSecond()
			endFirst()

			require.Len(t, rec.spans, 2)
			assert.Equal(t, "first", rec.spans[0].Name())
			assert.Equal(t, "second", rec.spans[1].Name())
		})
	})
}

func TestSpanRecorder_OnEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終了したspanを二重に記録しない", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			record(context.Background(), rec, "lonely")
			rec.OnEnd(rec.spans[0])

			assert.Equal(t, lonelySpan, rec.Render())
		})
	})
}

func TestSpanRecorder_Shutdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止後も記録を読める", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			record(context.Background(), rec, "lonely")
			require.NoError(t, rec.Shutdown(context.Background()))

			assert.Equal(t, lonelySpan, rec.Render())
		})
	})
}

func TestSpanRecorder_ForceFlush(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーを返さず記録を保つ", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			record(context.Background(), rec, "lonely")
			require.NoError(t, rec.ForceFlush(context.Background()))

			assert.Equal(t, lonelySpan, rec.Render())
		})
	})
}

func TestSpanRecorder_Render(t *testing.T) {
	t.Parallel()

	const parentLine = "1 \"parent\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=none\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親子の位置とtraceの違いを名前で描画する", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			parent := record(context.Background(), rec, "parent")
			first := record(parent, rec, "first")
			record(context.Background(), rec, "other")
			record(first, rec, "grandchild")
			record(parent, rec, "second")

			assert.Equal(t, parentLine+
				"1.1 \"first\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=1\n"+
				"2 \"other\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T2 parent=none\n"+
				"1.1.1 \"grandchild\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=1.1\n"+
				"1.2 \"second\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=1\n",
				rec.Render())
		})

		t.Run("親だけを外した差分を示す", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			record(context.Background(), rec, "parent")
			record(context.Background(), rec, "child")

			assert.Equal(t, parentLine+
				"2 \"child\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T2 parent=none\n",
				rec.Render())
		})
	})
}

func TestSpanRecorder_Relabel(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録したIDだけを描画と同じ名前に置き換える", func(t *testing.T) {
			t.Parallel()

			const unknownID = "0200000000000000"
			rec := NewSpanRecorder(t)
			parent := record(context.Background(), rec, "parent")
			child := record(parent, rec, "child")
			traceID, parentID := SpanIDsOf(parent)
			_, childID := SpanIDsOf(child)

			assert.Equal(t, "T1 1 1.1 "+unknownID,
				rec.Relabel(traceID+" "+parentID+" "+childID+" "+unknownID))
		})
	})
}

func TestSpanRecorder_snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り出した後に開始したspanは含まない", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			record(context.Background(), rec, "before")
			spans := rec.snapshot()
			record(context.Background(), rec, "after")

			require.Len(t, spans, 1)
			assert.Equal(t, "before", spans[0].Name())
		})
	})
}

func Test_labelSpans(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録に無い親を持つspanは根として数える", func(t *testing.T) {
			t.Parallel()

			outside := record(context.Background(), NewSpanRecorder(t), "outside")
			rec := NewSpanRecorder(t)
			root := record(context.Background(), rec, "root")
			orphan := record(outside, rec, "orphan")
			child := record(orphan, rec, "child")

			labels := labelSpans(rec.snapshot())

			assert.Equal(t, map[trace.TraceID]string{
				trace.SpanContextFromContext(root).TraceID():   "T1",
				trace.SpanContextFromContext(orphan).TraceID(): "T2",
			}, labels.traces)
			assert.Equal(t, map[trace.SpanID]string{
				trace.SpanContextFromContext(root).SpanID():   "1",
				trace.SpanContextFromContext(orphan).SpanID(): "2",
				trace.SpanContextFromContext(child).SpanID():  "2.1",
			}, labels.spans)
		})
	})
}

func Test_spanLabels_name(t *testing.T) {
	t.Parallel()

	labels := spanLabels{spans: map[trace.SpanID]string{{1}: "1.2"}}
	spanContext := func(id byte) trace.SpanContext {
		return trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{id}})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録にあるspanは位置の名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "1.2", labels.name(spanContext(1)))
		})

		t.Run("記録に無いspanは別プロセスのものかを添えてoutsideを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "outside remote=false", labels.name(spanContext(2)))
			assert.Equal(t, "outside remote=true", labels.name(spanContext(2).WithRemote(true)))
		})

		t.Run("無効なspanはnoneを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "none", labels.name(trace.SpanContext{}))
		})
	})
}

func Test_renderSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種別と状態と属性とeventとlinkを描画する", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			target := record(context.Background(), rec, "target")
			_, span := rec.TracerProvider().Tracer("scope").Start(context.Background(), "rich",
				trace.WithSpanKind(trace.SpanKindClient),
				trace.WithAttributes(attribute.String("b", "x"), attribute.Int("a", 1)),
				trace.WithLinks(trace.Link{
					SpanContext: trace.SpanContextFromContext(target),
					Attributes:  []attribute.KeyValue{attribute.Bool("linked", true)},
				}))
			span.AddEvent("happened", trace.WithAttributes(attribute.String("k", "v")))
			span.SetStatus(codes.Error, "失敗")
			span.End()
			spans := rec.snapshot()

			assert.Equal(t, `2 "rich" kind=client status=Error:"失敗" scope="scope" trace=T2 parent=none
  a=INT64:"1"
  b=STRING:"x"
  event "happened"
    k=STRING:"v"
  link 1
    linked=BOOL:"true"
`, renderSpan(spans[1], labelSpans(spans)))
		})

		t.Run("終了していないspanを区別する", func(t *testing.T) {
			t.Parallel()

			rec := NewSpanRecorder(t)
			_, end := rec.StartSpan(context.Background(), "open")
			defer end()
			spans := rec.snapshot()

			assert.Equal(t,
				"1 \"open\" kind=internal status=Unset:\"\" scope=\"testkit\" trace=T1 parent=none unfinished\n",
				renderSpan(spans[0], labelSpans(spans)))
		})
	})
}

func Test_renderAttributeLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された並びを変えずにキーの順で描画する", func(t *testing.T) {
			t.Parallel()

			attrs := []attribute.KeyValue{attribute.Int("b", 1), attribute.String("a", "x")}

			assert.Equal(t, "  a=STRING:\"x\"\n  b=INT64:\"1\"\n", renderAttributeLines(attrs, "  "))
			assert.Equal(t, attribute.Key("b"), attrs[0].Key)
		})
	})
}
