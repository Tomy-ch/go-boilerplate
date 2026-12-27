package testkit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/trace"
)

// emit は、body と attrs を持つ 1 件のレコードを rec へ送ります。
func emit(ctx context.Context, rec *LogRecorder, body string, attrs ...attribute.KeyValue) {
	var r log.Record
	r.SetTimestamp(time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC))
	r.SetSeverity(log.SeverityInfo)
	r.SetSeverityText("info")
	r.SetBody(attribute.StringValue(body))
	r.AddAttributes(attrs...)
	rec.LoggerProvider().Logger("scope").Emit(ctx, r)
}

func TestNewLogRecorder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も受け取っていなければ空の描画になる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, NewLogRecorder(t).Render())
		})
	})
}

func TestLogRecorder_LoggerProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返したLoggerProviderへの送出が描画に現れる", func(t *testing.T) {
			t.Parallel()

			rec := NewLogRecorder(t)
			emit(context.Background(), rec, "hello")

			assert.Contains(t, rec.Render(), `body=STRING:"hello"`)
		})
	})
}

func TestLogRecorder_Export(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡されたレコードを後から書き換えられても受け取った時点の値を保つ", func(t *testing.T) {
			t.Parallel()

			source := NewLogRecorder(t)
			emit(context.Background(), source, "hello",
				attribute.Int("a", 1), attribute.Int("b", 2), attribute.Int("c", 3),
				attribute.Int("d", 4), attribute.Int("e", 5), attribute.String("f", "before"))
			records := source.records

			rec := NewLogRecorder(t)
			require.NoError(t, rec.Export(context.Background(), records))
			records[0].AddAttributes(attribute.String("f", "after"))

			assert.Contains(t, source.Render(), `f=STRING:"after"`)
			assert.Contains(t, rec.Render(), `f=STRING:"before"`)
		})
	})
}

func TestLogRecorder_Shutdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止後も記録を読める", func(t *testing.T) {
			t.Parallel()

			rec := NewLogRecorder(t)
			emit(context.Background(), rec, "hello")
			require.NoError(t, rec.Shutdown(context.Background()))

			assert.Contains(t, rec.Render(), `body=STRING:"hello"`)
		})
	})
}

func TestLogRecorder_ForceFlush(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーを返さず記録を保つ", func(t *testing.T) {
			t.Parallel()

			rec := NewLogRecorder(t)
			emit(context.Background(), rec, "hello")
			require.NoError(t, rec.ForceFlush(context.Background()))

			assert.Contains(t, rec.Render(), `body=STRING:"hello"`)
		})
	})
}

func TestLogRecorder_Render(t *testing.T) {
	t.Parallel()

	const zeroIDs = "  trace_id=00000000000000000000000000000000 span_id=0000000000000000 flags=00\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取った順に本文と相関欄と属性を描画する", func(t *testing.T) {
			t.Parallel()

			rec := NewLogRecorder(t)
			emit(context.Background(), rec, "first", attribute.String("b", "1"), attribute.Int("a", 2))
			emit(context.Background(), rec, "second")

			const head = `scope="scope" severity=9 text="info" time=2026-01-02T03:04:05Z body=STRING:`
			assert.Equal(t, head+"\"first\"\n"+zeroIDs+"  b=STRING:\"1\"\n  a=INT64:\"2\"\n"+
				head+"\"second\"\n"+zeroIDs, rec.Render())
		})

		t.Run("相関欄だけが欠けた差分を示す", func(t *testing.T) {
			t.Parallel()

			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
				TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled,
			}))
			correlated, detached := NewLogRecorder(t), NewLogRecorder(t)
			emit(ctx, correlated, "hello")
			emit(context.Background(), detached, "hello")

			assert.Contains(t, correlated.Render(),
				"  trace_id=01000000000000000000000000000000 span_id=0200000000000000 flags=01\n")
			assert.Contains(t, detached.Render(), zeroIDs)
		})
	})
}
