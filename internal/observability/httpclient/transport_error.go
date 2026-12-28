package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
)

const (
	unknownNetworkOp = "network"
	malformedAddress = "ssrf guard: blocked malformed address"
	// plaintextHeader は、平文の HTTP の応答を TLS の見出しとして読んだときの値です。
	plaintextHeader = "HTTP/"
)

var (
	// unchangedErrors は、文が固定で、呼び出し側が値そのものを比べるエラーです。
	unchangedErrors = []error{
		io.EOF, io.ErrUnexpectedEOF, context.Canceled, context.DeadlineExceeded, http.ErrSchemeMismatch, errUnparsableLocation,
	}
	// fixedTexts は、標準ライブラリが値を埋め込まずに返す文です。
	fixedTexts = []string{
		"EOF",
		"unexpected EOF",
		"context canceled",
		"context deadline exceeded",
		"operation was canceled",
		"i/o timeout",
		"use of closed network connection",
		"http: server closed idle connection",
		"http: read on closed response body",
		"http2: client connection lost",
		"http2: timeout awaiting response headers",
		"net/http: TLS handshake timeout",
		"net/http: request canceled",
		"net/http: request canceled while waiting for connection",
		"net/http: timeout awaiting response headers",
	}
	// retriedTexts は、AWS SDK がエラーの文から探し、見つかれば再試行する語です。
	retriedTexts = []string{"use of closed network connection", "connection reset", "connection refused"}
	networkOps   = []string{"dial", "read", "write", "close", "set", "remote error", "local error"}
	networkNames = []string{"tcp", "tcp4", "tcp6", "udp", "udp4", "udp6"}
	syscallNames = []string{"connect", "read", "write", "writev", "sendfile", "splice", "socket", "getsockopt", "setsockopt"}
	guardErrors  = []error{errSSRFUnparsableAddress, errSSRFBlockedAddress, errSSRFReservedAddress, errSSRFPrivateAddress}
)

// errorSanitizingRoundTripper は、送信と応答の本文の読み取りのエラーを、SafeTransportError を通して返します。
// 平文の応答を示すエラーだけは、送信の失敗のとき、同じ値のまま返します（isPlaintextResponse）。
type errorSanitizingRoundTripper struct {
	inner http.RoundTripper
}

// errorSanitizingBody は、読み取りと Close のエラーを、SafeTransportError を通して返す本文です。
type errorSanitizingBody struct {
	inner io.ReadCloser
}

// SafeTransportError は、err の文を、相手が送った値やホスト名を含まない文に替えたエラーを返します。
// 判定は NewSafeError のとおりです。unchangedErrors のエラーは、同じ値のまま返します。
func SafeTransportError(err error) error {
	if err == nil || slices.Contains(unchangedErrors, err) {
		return err
	}
	text, _ := SafeTransportText(err)
	return NewSafeError(text, err)
}

// SafeTransportText は、err の代わりに外へ出してよい文を返します。
// 種類の分からないエラーでは、型の名前だけの文と false を返します。
// どちらの文にも、err の文にある再試行の語（retriedTexts）は残します。
func SafeTransportText(err error) (string, bool) {
	text, known := classifiedText(err)
	for _, retried := range retriedTexts {
		if strings.Contains(err.Error(), retried) && !strings.Contains(text, retried) {
			text += ": " + retried
		}
	}
	return text, known
}

func classifiedText(err error) (string, bool) {
	rules := []func(error) (string, bool){
		alreadySafeText, opErrorText, blockedText, fixedText, dnsText, tlsText, errnoText, sentinelText,
	}
	for _, rule := range rules {
		if text, ok := rule(err); ok {
			return text, true
		}
	}
	return fmt.Sprintf("unrecognized error (%T)", err), false
}

// RoundTrip は、内側へ委譲し、エラーと応答の本文を包みます。
// 101 の本文は書き込みにも使われるため、そのまま返します。
func (rt errorSanitizingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := rt.inner.RoundTrip(req)
	if err != nil && isPlaintextResponse(err) {
		return resp, err
	}
	if err != nil {
		return resp, SafeTransportError(err)
	}
	if resp.Body != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body = errorSanitizingBody{inner: resp.Body}
	}
	return resp, nil
}

// Read は、読めたバイト数を変えずに、エラーだけを替えます。
func (b errorSanitizingBody) Read(p []byte) (int, error) {
	n, err := b.inner.Read(p)
	return n, SafeTransportError(err)
}

// Close は、内側の本文を閉じ、エラーだけを替えます。
func (b errorSanitizingBody) Close() error {
	return SafeTransportError(b.inner.Close())
}

// isPlaintextResponse は、err が、TLS の相手から平文の HTTP の応答を受けた tls.RecordHeaderError そのものかを返します。
// net/http は型を直接比べて http.ErrSchemeMismatch に替えるため、包むと判定が変わります。
func isPlaintextResponse(err error) bool {
	var header tls.RecordHeaderError
	return xerrors.As(err, &header) && slices.Contains([]error{header}, err) &&
		string(header.RecordHeader[:]) == plaintextHeader
}

func alreadySafeText(err error) (string, bool) {
	var safe safeTexter
	if xerrors.As(err, &safe) {
		return safe.safeText(), true
	}
	return "", false
}

func opErrorText(err error) (string, bool) {
	var op *net.OpError
	if !xerrors.As(err, &op) || op.Err == nil {
		return "", false
	}
	text := unknownNetworkOp
	if slices.Contains(networkOps, op.Op) {
		text = op.Op
	}
	if slices.Contains(networkNames, op.Net) {
		text += " " + op.Net
	}
	separator := " "
	if source := addressText(op.Source); source != "" {
		text += separator + source
		separator = "->"
	}
	if address := addressText(op.Addr); address != "" {
		text += separator + address
	}
	cause, _ := SafeTransportText(op.Err)
	return text + ": " + cause, true
}

// addressText は、addr が数字の IP とポートのときだけ、その文字を返します。
func addressText(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	parsed, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return ""
	}
	return netip.AddrPortFrom(parsed.Addr().WithZone(""), parsed.Port()).String()
}

func blockedText(err error) (string, bool) {
	var blocked *blockedDestinationError
	if !xerrors.As(err, &blocked) {
		return "", false
	}
	text := malformedAddress
	for _, reason := range guardErrors {
		if xerrors.Is(blocked.cause, reason) {
			text = reason.Error()
		}
	}
	if blocked.addr.IsValid() {
		text = blocked.addr.WithZone("").String() + ": " + text
	}
	return text, true
}

func fixedText(err error) (string, bool) {
	text := err.Error()
	return text, slices.Contains(fixedTexts, text)
}

func dnsText(err error) (string, bool) {
	var dns *net.DNSError
	switch {
	case !xerrors.As(err, &dns):
		return "", false
	case dns.IsNotFound:
		return "dns lookup failed (host not found)", true
	case dns.IsTimeout:
		return "dns lookup failed (timeout)", true
	default:
		return "dns lookup failed", true
	}
}

func tlsText(err error) (string, bool) {
	var (
		header      tls.RecordHeaderError
		alert       tls.AlertError
		hostname    x509.HostnameError
		authority   x509.UnknownAuthorityError
		invalid     x509.CertificateInvalidError
		verifyError *tls.CertificateVerificationError
	)
	switch {
	case xerrors.As(err, &header):
		return "tls: invalid record header", true
	case xerrors.As(err, &alert):
		return alert.Error(), true
	case isAlertText(err.Error()):
		return err.Error(), true
	case xerrors.As(err, &hostname):
		return "tls: certificate is not valid for the host", true
	case xerrors.As(err, &authority):
		return "tls: certificate signed by unknown authority", true
	case xerrors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "tls: certificate has expired or is not yet valid", true
	case xerrors.As(err, &invalid), xerrors.As(err, &verifyError):
		return "tls: certificate is invalid", true
	default:
		return "", false
	}
}

// isAlertText は、text が TLS の alert の文かを返します。
// net.OpError が運ぶ alert の型は公開されていないため、同じ文を返す tls.AlertError の全部の値と比べます。
func isAlertText(text string) bool {
	for code := tls.AlertError(0); ; code++ {
		if code.Error() == text {
			return true
		}
		if code == math.MaxUint8 {
			return false
		}
	}
}

func errnoText(err error) (string, bool) {
	var errno syscall.Errno
	if !xerrors.As(err, &errno) {
		return "", false
	}
	text := errno.Error()
	for _, name := range syscallNames {
		if err.Error() == name+": "+text {
			return err.Error(), true
		}
	}
	return text, true
}

func sentinelText(err error) (string, bool) {
	for _, reason := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF, io.EOF, net.ErrClosed} {
		if xerrors.Is(err, reason) {
			return reason.Error(), true
		}
	}
	return "", false
}
