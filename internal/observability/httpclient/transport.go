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
// transport チェーンは外側から redact(退避) → otelhttp(span生成) → sanitize(エラーの文) → restore(復元) → guardedTransport の順です。
// otelhttp は span の url.full を req.URL.String() から算出しクエリ・フラグメント込みで記録するため、otelhttp へ
// 渡す前にこれらを退避・除去し、実送信直前に復元することで span からのみ落とします（実リクエストは無改変）。
//
// otelhttp はエラーの文を span へ記録するため、文を直す sanitize は otelhttp のすぐ内側に置きます。
// sanitize より外側に、URL などの値をエラーの文へ入れる層を挟まないでください。
func newHTTPClientTransport(
	tp trace.TracerProvider, propagator propagation.TextMapPropagator,
	control func(allowPrivateNetwork bool) dialControl,
) *HTTPClientTransport {
	rt := otelhttp.NewTransport(
		errorSanitizingRoundTripper{inner: urlSecretRestoringRoundTripper{base: newGuardedTransport(control)}},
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
