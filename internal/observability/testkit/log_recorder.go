package testkit

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// 属性の上限は SDK の既定値です。明示しないと実行環境の環境変数で変わります。
const (
	attributeCountLimit = 128
	unlimitedLength     = -1
)

// LogRecorder は、OTLP へ渡る直前のログレコードを保持する記録器です。
type LogRecorder struct {
	provider *sdklog.LoggerProvider

	mu      sync.Mutex
	records []sdklog.Record
}

// NewLogRecorder は、テスト終了時に停止する LogRecorder を返します。
func NewLogRecorder(t *testing.T) *LogRecorder {
	t.Helper()

	r := &LogRecorder{}
	r.provider = sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(r)),
		sdklog.WithAttributeCountLimit(attributeCountLimit),
		sdklog.WithAttributeValueLengthLimit(unlimitedLength),
	)
	t.Cleanup(func() { require.NoError(t, r.provider.Shutdown(context.Background())) })

	return r
}

// LoggerProvider は、ログ core へ注入する LoggerProvider を返します。
func (r *LogRecorder) LoggerProvider() *sdklog.LoggerProvider { return r.provider }

// Export は、レコードの複製を保持します。
func (r *LogRecorder) Export(_ context.Context, records []sdklog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range records {
		r.records = append(r.records, records[i].Clone())
	}

	return nil
}

// Shutdown は、保持したレコードを変更せずに戻ります。
func (*LogRecorder) Shutdown(context.Context) error { return nil }

// ForceFlush は、保持したレコードを変更せずに戻ります。
func (*LogRecorder) ForceFlush(context.Context) error { return nil }

// Render は、保持したレコードを受け取った順に描画します。
// 標準の相関欄（trace_id / span_id / flags）は、同名の属性と区別できるよう見出し行に置きます。
func (r *LogRecorder) Render() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var b strings.Builder
	for i := range r.records {
		rec := &r.records[i]
		fmt.Fprintf(&b, "scope=%q severity=%d text=%q time=%s body=%s\n",
			rec.InstrumentationScope().Name, rec.Severity(), rec.SeverityText(),
			rec.Timestamp().Format(time.RFC3339Nano), renderValue(rec.Body()))
		fmt.Fprintf(&b, "  trace_id=%s span_id=%s flags=%s\n", rec.TraceID(), rec.SpanID(), rec.TraceFlags())
		rec.WalkAttributes(func(kv attribute.KeyValue) bool {
			fmt.Fprintf(&b, "  %s\n", renderAttributes([]attribute.KeyValue{kv}))

			return true
		})
	}

	return b.String()
}
