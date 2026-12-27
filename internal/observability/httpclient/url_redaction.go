package httpclient

import (
	"context"
	"net/http"
)

// spanQueryRedactionKey は、span 記録用に URL から一時退避した機密構成要素を運ぶ ctx キーです。
type spanQueryRedactionKey struct{}

// redactedURLParts は、span 記録のために URL から一時退避する機密になり得る構成要素です。
// フラグメントは実 HTTP リクエストには送出されませんが、url.full には現れるため退避対象に含めます。
type redactedURLParts struct {
	rawQuery    string
	fragment    string
	rawFragment string
}

// spanURLRedactingRoundTripper は、otelhttp が span の url.full へ記録する URL からクエリ・フラグメントを
// ctx へ退避して取り除きます（チェーン全体の順序は newHTTPClientTransport を参照）。
// クエリ・フラグメントは機密になり得るため既定で全除去します（infrastructure/httpclient のエラーメッセージ redaction＝redactURL と同方針）。
// userinfo は otelhttp が url.full 算出時に別途除去するため、ここでは扱いません。
type spanURLRedactingRoundTripper struct {
	inner http.RoundTripper
}

// urlSecretRestoringRoundTripper は、span 記録のために除去した機密構成要素を実送信直前に URL へ復元する base transport です。
// otelhttp は復元前に url.full を記録済みのため、ここでの復元は span へ影響しません。
type urlSecretRestoringRoundTripper struct {
	base http.RoundTripper
}

// RoundTrip は、クエリ・フラグメントを ctx へ退避し URL から除去した clone を otelhttp へ渡します。
func (rt spanURLRedactingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || (req.URL.RawQuery == "" && req.URL.Fragment == "" && req.URL.RawFragment == "") {
		return rt.inner.RoundTrip(req)
	}
	// http.RoundTripper は呼び出し元の Request を変更してはならないため clone する。
	parts := redactedURLParts{
		rawQuery:    req.URL.RawQuery,
		fragment:    req.URL.Fragment,
		rawFragment: req.URL.RawFragment,
	}
	cloned := req.Clone(context.WithValue(req.Context(), spanQueryRedactionKey{}, parts))
	cloned.URL.RawQuery = ""
	cloned.URL.Fragment = ""
	cloned.URL.RawFragment = ""
	return rt.inner.RoundTrip(cloned)
}

// RoundTrip は、退避済みの機密構成要素があれば URL へ復元してから base へ委譲します。
func (rt urlSecretRestoringRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if parts, ok := req.Context().Value(spanQueryRedactionKey{}).(redactedURLParts); ok && req.URL != nil {
		req.URL.RawQuery = parts.rawQuery
		req.URL.Fragment = parts.fragment
		req.URL.RawFragment = parts.rawFragment
	}
	return rt.base.RoundTrip(req)
}
