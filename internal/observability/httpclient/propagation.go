package httpclient

import (
	"context"

	"go.opentelemetry.io/otel/propagation"
)

// tracePropagationKey は、outbound 呼び出しでトレース伝搬を行うかのフラグを保持する ctx キーです。
type tracePropagationKey struct{}

// conditionalPropagator は、ctx のフラグが false のとき Inject を抑止する propagator です。
type conditionalPropagator struct {
	inner propagation.TextMapPropagator
}

// ContextWithTracePropagation は、この outbound 呼び出しで traceparent/baggage を注入するかを ctx に設定します。
func ContextWithTracePropagation(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, tracePropagationKey{}, enabled)
}

// Inject は、伝搬フラグが明示的に false の場合のみ注入を抑止し、それ以外は内側へ委譲します。
func (p conditionalPropagator) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	if enabled, ok := ctx.Value(tracePropagationKey{}).(bool); ok && !enabled {
		return
	}
	p.inner.Inject(ctx, carrier)
}

// Extract は、内側の propagator へ委譲します。
func (p conditionalPropagator) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	return p.inner.Extract(ctx, carrier)
}

// Fields は、内側の propagator へ委譲します。
func (p conditionalPropagator) Fields() []string {
	return p.inner.Fields()
}
