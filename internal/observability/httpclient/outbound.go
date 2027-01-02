package httpclient

import (
	"net/http"
	"net/url"

	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"go.opentelemetry.io/otel/trace/noop"
)

const maxOutboundRedirects = 10

// sensitiveRedirectHeaders は、最初のホストを離れた転送で外すヘッダです。AWS SDK 既定のクライアントが外すものと同じ一覧にします。
var sensitiveRedirectHeaders = []string{
	"X-Amz-Security-Token",
	"X-Amz-S3session-Token",
	"X-Amz-Server-Side-Encryption-Customer-Algorithm",
	"X-Amz-Server-Side-Encryption-Customer-Key",
	"X-Amz-Server-Side-Encryption-Customer-Key-Md5", // ヘッダの名前で、ハッシュの計算ではない // DevSkim: ignore DS126858
	"X-Amz-Copy-Source-Server-Side-Encryption-Customer-Algorithm",
	"X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key",
	"X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key-Md5", // ヘッダの名前で、ハッシュの計算ではない // DevSkim: ignore DS126858
	"X-Amz-Sso_bearer_token",
}

// OutboundHTTPClient は、SSRF ガード付き transport を持つ外部 SDK 向けの HTTP クライアントです。
// 自前の substrate（infrastructure/httpclient）を通せない SDK へ渡すための型で、素の *http.Client と
// 取り違えないよう名前を持たせています。
// 送信の口は Do だけです。*http.Client を公開すると、エラーの URL を直さずに送れてしまいます。
type OutboundHTTPClient struct {
	client *http.Client
}

// policyStampingRoundTripper は、通過する全リクエストへ固定の SSRF ガード方針を適用する RoundTripper です。
type policyStampingRoundTripper struct {
	inner               http.RoundTripper
	allowPrivateNetwork bool
}

// NewOutboundHTTPClient は、SSRF ガード付き transport を持つ OutboundHTTPClient を返します。
//
// SDK は独自のリトライとタイムアウトを持つため、ここで与えるのは transport だけで、breaker や
// budget は載せません。
//
// allowPrivateNetwork はこの client を通る全リクエストへ一律に適用します。SDK は呼び出し側の ctx を
// そのままリクエストへ渡すため、呼び出しごとに ctx へ積む形にすると、積み忘れた経路が黙って既定値で
// 通ってしまいます。link-local（クラウドメタデータ等）の拒否はフラグに依らず常に効きます。
func NewOutboundHTTPClient(t *HTTPClientTransport, allowPrivateNetwork bool) *OutboundHTTPClient {
	return &OutboundHTTPClient{
		client: &http.Client{
			Transport: policyStampingRoundTripper{
				inner:               t.RoundTripper(),
				allowPrivateNetwork: allowPrivateNetwork,
			},
			CheckRedirect: limitedRedirectForOutbound,
		},
	}
}

// NewDisabledOutboundHTTPClient は、スパンを一切送出しない OutboundHTTPClient を返します。
// DI グラフを組まない CLI が infra 実装を直接組み立てる場合に用います。SSRF ガードは計装の有無に
// 依らず効くため、この経路でも link-local は拒否されます。
func NewDisabledOutboundHTTPClient(allowPrivateNetwork bool) *OutboundHTTPClient {
	return NewOutboundHTTPClient(
		NewHTTPClientTransport(noop.NewTracerProvider(), observability.NewTextMapPropagator()),
		allowPrivateNetwork,
	)
}

// Do は、req を送ります。失敗したときの *url.Error は、RedactURLError を通して返します。
func (c *OutboundHTTPClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.client.Do(req)
	var urlErr *url.Error
	if xerrors.As(err, &urlErr) {
		return resp, RedactURLError(urlErr)
	}
	return resp, err
}

// RoundTrip は、方針を ctx へ積んだ clone を内側へ委譲します。
func (rt policyStampingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return rt.inner.RoundTrip(
		req.Clone(ContextWithAllowPrivateNetwork(req.Context(), rt.allowPrivateNetwork)),
	)
}

// limitedRedirectForOutbound は、メソッドと本文を保つ 307 / 308 だけ追従し、他は最終レスポンス
// （3xx）をそのまま返します。
//
// 全面禁止にしないのは、AWS SDK 既定のクライアントが同じ範囲で追従するためです。HTTPClient を
// 明示した時点で SDK 側の追従は効かなくなるので、ここで同じ範囲を持たないと、S3 が 307 を返す
// 場面（作成直後のバケット等）で操作が失敗するようになります。
// 追従先も同じ transport を通るため、link-local / private 宛ての判定は追従後の接続にも効きます。
// 最初のホストを離れた後は、SDK 既定のクライアントと同じヘッダを外します。
func limitedRedirectForOutbound(req *http.Request, via []*http.Request) error {
	if req.Response == nil || len(via) >= maxOutboundRedirects {
		return http.ErrUseLastResponse
	}
	switch req.Response.StatusCode {
	case http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if redirectLeftOriginalHost(req, via) {
			for _, name := range sensitiveRedirectHeaders {
				req.Header.Del(name)
			}
		}
		return nil
	default:
		return http.ErrUseLastResponse
	}
}

// redirectLeftOriginalHost は、req を含む転送の列が、最初の要求と違うホスト（ポートを含む）を一度でも通ったかを返します。
// net/http は転送のたびに最初の要求のヘッダを写すため、元のホストへ戻った後も true を返し、外し続けさせます。
func redirectLeftOriginalHost(req *http.Request, via []*http.Request) bool {
	if len(via) == 0 {
		return false
	}
	host := via[0].URL.Host
	if req.URL.Host != host {
		return true
	}
	for _, passed := range via[1:] {
		if passed.URL.Host != host {
			return true
		}
	}
	return false
}
