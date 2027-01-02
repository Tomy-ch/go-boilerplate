package httpclient

import (
	"context"
	"syscall"
	"testing"

	"go-boilerplate/internal/observability"

	"go.opentelemetry.io/otel/trace/noop"
)

// NewNoopHTTPClientTransport は、テスト用に no-op TracerProvider と実 propagator から HTTPClientTransport を
// 生成します。SSRF ガードは無効化（loopback/httptest 宛てを許可）します。
func NewNoopHTTPClientTransport(t *testing.T) *HTTPClientTransport {
	t.Helper()
	return newHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator(), permissiveDialControl)
}

// NewGuardedHTTPClientTransport は、テスト用に no-op TracerProvider と実 propagator から
// HTTPClientTransport を生成します。NewNoopHTTPClientTransport と違い SSRF ガードは有効なままなので、
// private 網宛ての可否そのものを検証する用途に使います。
func NewGuardedHTTPClientTransport(t *testing.T) *HTTPClientTransport {
	t.Helper()
	return NewHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator())
}

// permissiveDialControl は、すべての接続を許可する dial control を返します（テスト用）。
func permissiveDialControl(bool) dialControl {
	return func(context.Context, string, string, syscall.RawConn) error {
		return nil
	}
}
