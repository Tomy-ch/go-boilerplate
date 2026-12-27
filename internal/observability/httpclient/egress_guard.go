package httpclient

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	maxIdleConns          = 100
	idleConnTimeout       = 90 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	expectContinueTimeout = 1 * time.Second
)

// cgnatPrefix は、CGNAT 共有アドレス空間（RFC 6598, 100.64.0.0/10）です。
// Go の netip.Addr.IsPrivate は RFC1918 / ULA(fc00::/7) のみで CGNAT を含まないため、
// private 不許可時のブロック対象として明示的に判定します（クラウド内部用途の SSRF 面を塞ぐ）。
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// nat64WellKnownPrefix は、NAT64 の Well-Known Prefix（RFC 6052）です。埋め込み IPv4 を剥がして
// 判定しないと 64:ff9b::7f00:1（=127.0.0.1）等で IPv4 ガードを迂回されるため明示判定します。
var nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")

// reservedPrefixes は、bogon/予約帯として常時拒否する CIDR 一覧です。
// これらは正当な宛先になり得ないため、allowPrivateNetwork フラグに関わらずブロックします。
var reservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // RFC 1122/6890 「このネットワーク」（IsUnspecified は 0.0.0.0 ちょうどしか捕捉しない）
	netip.MustParsePrefix("240.0.0.0/4"),     // RFC 1112/6890 将来予約（Future Use）
	netip.MustParsePrefix("192.0.0.0/24"),    // RFC 6890 IETF プロトコル割当（IETF Protocol Assignments）
	netip.MustParsePrefix("192.0.2.0/24"),    // RFC 5737 TEST-NET-1（ドキュメント/テスト用）
	netip.MustParsePrefix("198.51.100.0/24"), // RFC 5737 TEST-NET-2（ドキュメント/テスト用）
	netip.MustParsePrefix("203.0.113.0/24"),  // RFC 5737 TEST-NET-3（ドキュメント/テスト用）
	netip.MustParsePrefix("198.18.0.0/15"),   // RFC 2544 ベンチマーク測定用（Benchmarking）
	netip.MustParsePrefix("2001:db8::/32"),   // RFC 3849 IPv6 ドキュメント用（Documentation）
}

var (
	// errSSRFUnparsableAddress は、接続先アドレスをパースできず fail-close で拒否した場合のエラーです。
	errSSRFUnparsableAddress = xerrors.New("ssrf guard: blocked unparsable address")
	// errSSRFBlockedAddress は、link-local / unspecified の接続先を拒否した場合のエラーです。
	errSSRFBlockedAddress = xerrors.New("ssrf guard: blocked address")
	// errSSRFReservedAddress は、bogon/予約帯の接続先を拒否した場合のエラーです。
	errSSRFReservedAddress = xerrors.New("ssrf guard: blocked reserved address")
	// errSSRFPrivateAddress は、loopback / private / CGNAT の接続先を、許可フラグが無いまま拒否した場合のエラーです。
	errSSRFPrivateAddress = xerrors.New("ssrf guard: blocked private/loopback address")
)

// blockedDestinationError は、接続先の検査が接続を拒否したことを表します。
type blockedDestinationError struct {
	cause error
	// addr は、拒否した接続先です。数字の IP として読めなかったときはゼロ値です。
	addr netip.Addr
}

// dialControl は、接続直前に呼ばれる net.Dialer の ControlContext 関数の型です。
type dialControl = func(ctx context.Context, network, address string, c syscall.RawConn) error

// guardedTransport は、private/loopback 宛て接続の許可ごとに接続プールを分けた transport です。
type guardedTransport struct {
	allowed http.RoundTripper
	denied  http.RoundTripper
}

// allowPrivateNetworkKey は、private/loopback 宛て接続を許可するかのフラグを保持する ctx キーです。
type allowPrivateNetworkKey struct{}

// ContextWithAllowPrivateNetwork は、この outbound 呼び出しで private/loopback 宛て接続を許可するかを ctx に設定します。
func ContextWithAllowPrivateNetwork(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, allowPrivateNetworkKey{}, allowed)
}

// IsDestinationBlocked は、err が接続先の検査による拒否かを返します。
func IsDestinationBlocked(err error) bool {
	var blocked *blockedDestinationError
	return xerrors.As(err, &blocked)
}

// Error は、拒否の理由を返します。
func (e *blockedDestinationError) Error() string {
	return e.cause.Error()
}

// Unwrap は、拒否の理由のエラーを返します。
func (e *blockedDestinationError) Unwrap() error {
	return e.cause
}

// RetryableError は、AWS SDK が再試行の判定に使う印で、常に false を返します。
func (*blockedDestinationError) RetryableError() bool {
	return false
}

// newGuardedTransport は、許可ごとに control が返す dial control を固定した guardedTransport を返します。
func newGuardedTransport(control func(allowPrivateNetwork bool) dialControl) guardedTransport {
	return guardedTransport{
		allowed: newGuardedBaseTransport(control(true)),
		denied:  newGuardedBaseTransport(control(false)),
	}
}

// RoundTrip は、ctx の許可に対応するプールへ委譲します。
//
// 接続先の検査は dial のときだけ働き、張り済みの接続には働きません。許可の異なる要求がプールを共有すると、
// 許可側が張った接続を拒否側が検査なしで使えてしまいます。
func (t guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if allowPrivateNetworkFromContext(req.Context()) {
		return t.allowed.RoundTrip(req)
	}
	return t.denied.RoundTrip(req)
}

// newGuardedBaseTransport は、指定の dial control を備えた base transport を返します。
// 接続を張る経路は DialContext だけにします。http.DefaultTransport を写すと、そこに設定された TLS 用の dial が
// 検査を通らずに使われるため、標準の値を書き並べて組み立てます。
func newGuardedBaseTransport(control dialControl) *http.Transport {
	dialer := &net.Dialer{ControlContext: control}
	// 不変条件: proxy 経由では dial 先が宛先ではなく proxy になり、guardedDialControl の宛先 IP 検査が
	// 素通りする（SSRF ガードの無効化）。Proxy は設定せず、
	// 宛先へ直結してガードを常に宛先 IP に効かせる（ADR-0025 (egress-ssrf-guard) の最終宛先 IP 検査と整合）。
	// 運用注意: 直接 egress を遮断し forward proxy 必須にした環境では outbound HTTP が全断する
	// （HTTP_PROXY 注入では復活せず、ネットワーク層での吸収が必要）。
	return &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxIdleConns,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ExpectContinueTimeout: expectContinueTimeout,
	}
}

// guardedDialControl は、名前解決後の実接続先 IP を検査する SSRF ガードです（DNS rebinding も防ぎます）。
// パース不能なアドレスは fail-close で拒否し、zone 付き IPv6 リテラルは zone を落として判定し、
// link-local / unspecified / bogon予約帯は常に拒否、loopback / private / CGNAT は allowPrivateNetwork が false なら拒否します。
func guardedDialControl(allowPrivateNetwork bool) dialControl {
	return func(_ context.Context, _, address string, _ syscall.RawConn) error {
		return checkDestination(address, allowPrivateNetwork)
	}
}

// checkDestination は、address（IP:port）への接続を拒否する場合に blockedDestinationError を返します。
func checkDestination(address string, allowPrivateNetwork bool) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return &blockedDestinationError{cause: xerrors.Wrap(err, "ssrf guard: blocked malformed address "+address)}
	}
	dialed, err := netip.ParseAddr(host)
	if err != nil {
		return &blockedDestinationError{cause: xerrors.Wrap(errSSRFUnparsableAddress, host)}
	}
	// zone を落として family を正規化し、Prefix 判定を IPv4-mapped/zone 付きでも取りこぼさないようにする。
	addr := dialed.Unmap().WithZone("")
	// 埋め込み IPv4 を取り出し、以降の loopback/private/予約帯判定を実宛先に効かせる。
	if nat64WellKnownPrefix.Contains(addr) {
		b := addr.As16()
		addr = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return &blockedDestinationError{cause: xerrors.Wrap(errSSRFBlockedAddress, host), addr: dialed}
	}
	// bogon/予約帯は正当な宛先にならないため allowPrivateNetwork フラグに関わらず常時拒否する。
	for _, p := range reservedPrefixes {
		if p.Contains(addr) {
			return &blockedDestinationError{cause: xerrors.Wrap(errSSRFReservedAddress, host), addr: dialed}
		}
	}
	if !allowPrivateNetwork && (addr.IsLoopback() || addr.IsPrivate() || cgnatPrefix.Contains(addr)) {
		return &blockedDestinationError{cause: xerrors.Wrap(errSSRFPrivateAddress, host), addr: dialed}
	}
	return nil
}

// allowPrivateNetworkFromContext は、ctx の private 許可フラグを返します（未設定は安全側の false）。
func allowPrivateNetworkFromContext(ctx context.Context) bool {
	allowed, ok := ctx.Value(allowPrivateNetworkKey{}).(bool)
	return ok && allowed
}
