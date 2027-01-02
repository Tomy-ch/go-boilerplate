package httpclient

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// unparsableLocationPrefix は、解釈できない Location を受け取った net/http のエラーの文の、値より前の部分です。
	unparsableLocationPrefix = `failed to parse Location header "`
	// maskedPassword は、net/http がエラーの URL のパスワードと置き換える文字です。
	maskedPassword = ":***@"
	// unredactableURL は、伏せる部分の境目が分からない URL の代わりに使う文字です。
	unredactableURL = "upstream"
)

var errUnparsableLocation = xerrors.New("failed to parse Location header")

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
// クエリ・フラグメントは機密になり得るため既定で全除去します（エラーの URL を直す RedactURLError と同方針）。
// userinfo は otelhttp が url.full 算出時に別途除去するため、ここでは扱いません。
type spanURLRedactingRoundTripper struct {
	inner http.RoundTripper
}

// urlSecretRestoringRoundTripper は、span 記録のために除去した機密構成要素を実送信直前に URL へ復元する base transport です。
// otelhttp は復元前に url.full を記録済みのため、ここでの復元は span へ影響しません。
type urlSecretRestoringRoundTripper struct {
	base http.RoundTripper
}

// RedactURLError は、err の URL からクエリ・userinfo・フラグメントを除いた新しい *url.Error を返します。
// URL は、net/http がパスワードを伏せたものです。userinfo の終わりが決まらなければ、全体を「upstream」にします。
// 原因は SafeTransportError を通します。解釈できない Location の値は、原因を固定のエラーに替えて除きます。
func RedactURLError(err *url.Error) *url.Error {
	cause := err.Err
	if cause != nil && strings.HasPrefix(cause.Error(), unparsableLocationPrefix) {
		cause = errUnparsableLocation
	}
	target := unredactableURL
	if hasClearUserinfo(err.URL) {
		target = RedactURL(err.URL)
	}
	return &url.Error{Op: err.Op, URL: target, Err: SafeTransportError(cause)}
}

// RedactURL は、rawURL からクエリ・userinfo・フラグメントを除き、scheme・host・path を残します。
// 設定や応答からそのまま取った URL に使います。読めない URL と、host の無い URL は、全体を「upstream」にします。
func RedactURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return unredactableURL
	}
	parsed.RawQuery = ""
	parsed.User = nil
	parsed.Fragment = ""
	return parsed.String()
}

// hasClearUserinfo は、パスワードを伏せた rawURL の userinfo の終わりが 1 か所に決まるかを返します。
func hasClearUserinfo(rawURL string) bool {
	masks := strings.Count(rawURL, maskedPassword)
	if masks == 0 {
		return true
	}
	_, rest, _ := strings.Cut(rawURL, "//")
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	return masks == 1 && strings.Contains(authority, maskedPassword)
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
