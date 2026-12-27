package observability

import (
	"context"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"

	"go.opentelemetry.io/otel/trace"
)

// SpanIDFromContext は、ctx が持つ span の SpanID を 16 進表記で返します。有効な span が無ければ空文字を返します。
func SpanIDFromContext(ctx context.Context) string {
	spanCtx := trace.SpanContextFromContext(ctx)
	if !spanCtx.IsValid() {
		return ""
	}

	return spanCtx.SpanID().String()
}

// NewTraceExtractor は、ctx から trace_id / span_id を抽出する logging.TraceExtractor を返します。
// obs 無効時・ctx に有効な span が無い場合は 3 番目の戻り値 false を返し、Logger 側の trace 注入を
// 抑止します。
func NewTraceExtractor(obsCfg *config.ObservabilityConfig) logging.TraceExtractor {
	return func(ctx context.Context) (string, string, bool) {
		if !obsCfg.Enabled() {
			return "", "", false
		}
		spanCtx := trace.SpanFromContext(ctx).SpanContext()
		if !spanCtx.IsValid() {
			return "", "", false
		}
		return spanCtx.TraceID().String(), spanCtx.SpanID().String(), true
	}
}
