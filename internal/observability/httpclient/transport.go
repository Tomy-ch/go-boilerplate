// Package httpclient は、接続先の検査と OTel の計装を備えた、外向き HTTP の transport と client を提供します。
package httpclient

import (
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// HTTPClientTransport は、otelhttp 計装済みの outbound transport を包む不透明な型です。
type HTTPClientTransport struct {
	rt http.RoundTripper
}

// NewHTTPClientTransport は、SSRF ガード付き base transport を otelhttp で計装した outbound transport を生成します。
//
// HTTP span 生成は自動化し、traceparent/baggage の outgoing inject は ContextWithTracePropagation の
// フラグに従って外部 downstream への伝搬を抑止できます。private/loopback 宛て接続は
// ContextWithAllowPrivateNetwork のフラグで制御し、link-local（クラウドメタデータ等）は常に拒否します。
func NewHTTPClientTransport(tp trace.TracerProvider, propagator propagation.TextMapPropagator) *HTTPClientTransport {
	return newHTTPClientTransport(tp, propagator, guardedDialControl)
}

// newHTTPClientTransport は、dial control を差し替え可能にした内部コンストラクタです。
//
// transport チェーンは外側から redact(退避) → otelhttp(span生成) → restore(復元) → guardedBase の順です。
// otelhttp は span の url.full を req.URL.String() から算出しクエリ・フラグメント込みで記録するため、otelhttp へ
// 渡す前にこれらを退避・除去し、実送信直前に復元することで span からのみ落とします（実リクエストは無改変）。
//
// 不変条件: otelhttp の base には URL をエラーメッセージへ整形しない素の RoundTripper（*http.Transport）を渡します。
// エラー時 otelhttp は span へ err.Error() を記録するため、base が *url.Error（URL 込み）を返す層（例: http.Client
// でのラップ）だと復元後のクエリがエラー span へ漏れます。この境界を跨ぐ RoundTripper を挟む改修は避けてください。
func newHTTPClientTransport(
	tp trace.TracerProvider, propagator propagation.TextMapPropagator, control dialControl,
) *HTTPClientTransport {
	rt := otelhttp.NewTransport(
		urlSecretRestoringRoundTripper{base: newGuardedBaseTransport(control)},
		otelhttp.WithTracerProvider(tp),
		otelhttp.WithMeterProvider(metricnoop.NewMeterProvider()),
		otelhttp.WithPropagators(conditionalPropagator{inner: propagator}),
	)
	return &HTTPClientTransport{rt: spanURLRedactingRoundTripper{inner: rt}}
}

// RoundTripper は、ラップしている http.RoundTripper を返します。
func (t *HTTPClientTransport) RoundTripper() http.RoundTripper {
	return t.rt
}
