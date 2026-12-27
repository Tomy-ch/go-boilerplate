package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// malformedResponse は、HTTP として読めない応答です。
	malformedResponse = peerText + "\r\n\r\n"
	// malformedTrailer は、本文の終わりが読めない応答です。
	malformedTrailer = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n" + peerText + "\r\n\r\n"
)

// failingBody は、読み取りと Close の両方で err を返す本文です。
type failingBody struct {
	text string
	err  error
}

func (b failingBody) Read(p []byte) (int, error) { return copy(p, b.text), b.err }

func (b failingBody) Close() error { return b.err }

// selfNamedError は、種類として任意の文字を名乗るエラーです。
type selfNamedError struct{ error }

func (e *selfNamedError) ErrorType() string { return peerText }

// respondRoundTripper は、決めた応答を返す RoundTripper です。
type respondRoundTripper struct {
	resp *http.Response
	err  error
}

func (rt respondRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return rt.resp, rt.err
}

// refusedDial は、OS が接続を断ったときに net が返すものと同じ文のエラーを返します。
func refusedDial() *net.OpError {
	return &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1000},
		Err: xerrors.Wrap(syscall.ECONNREFUSED, "connect"),
	}
}

// newRawServer は、どの要求にも response をそのまま書いて接続を切るサーバーを起動し、その URL を返します。
func newRawServer(t *testing.T, response string) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, response)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// sendTo は、検査を外した transport で target へ送り、http.Client が返したエラーを返します。
func sendTo(t *testing.T, target string) error {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	require.NoError(t, err)
	resp, err := (&http.Client{Transport: NewNoopHTTPClientTransport(t).RoundTripper()}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, err = io.ReadAll(resp.Body)
	return err
}

func TestSafeTransportError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文が固定で値を比べられるエラーは、同じ値のまま返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, SafeTransportError(nil))
			for _, err := range []error{
				io.EOF, io.ErrUnexpectedEOF, context.Canceled, context.DeadlineExceeded, http.ErrSchemeMismatch,
				errUnparsableLocation,
			} {
				assert.Equal(t, err, SafeTransportError(err))
			}
		})

		t.Run("平文のサーバーへ TLS でつないだ失敗は、http.ErrSchemeMismatch のまま判定できる", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(srv.Close)

			err := sendTo(t, strings.Replace(srv.URL, "http://", "https://", 1))

			require.ErrorIs(t, err, http.ErrSchemeMismatch)
		})

		t.Run("ほかのエラーは文を替え、判定は元のまま", func(t *testing.T) {
			t.Parallel()

			got := SafeTransportError(&net.DNSError{Name: peerText, IsNotFound: true})

			var dns *net.DNSError
			require.True(t, xerrors.As(got, &dns))
			assert.True(t, dns.IsNotFound)
			assert.NotContains(t, got.Error(), peerText)
		})
	})
}

func TestSafeTransportText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類の分からないエラーは、型の名前だけにして false を返す", func(t *testing.T) {
			t.Parallel()

			got, ok := SafeTransportText(&url.Error{Op: peerText, URL: peerText, Err: xerrors.New(peerText)})

			assert.False(t, ok)
			assert.Equal(t, "unrecognized error (*url.Error)", got)
		})

		t.Run("SDK が再試行の判定に使う語は、種類が分からなくても残す", func(t *testing.T) {
			t.Parallel()

			for _, retried := range []string{"use of closed network connection", "connection reset", "connection refused"} {
				got, ok := SafeTransportText(xerrors.New(peerText + " " + retried))

				assert.False(t, ok)
				assert.True(t, strings.HasSuffix(got, ": "+retried), got)
				assert.NotContains(t, got, peerText)
			}
		})

		t.Run("SDK が再試行の判定に使う語は、種類の分かるエラーでも残す", func(t *testing.T) {
			t.Parallel()

			got, ok := SafeTransportText(xerrors.Wrap(io.ErrUnexpectedEOF, peerText+" connection reset"))

			assert.True(t, ok)
			assert.Equal(t, "unexpected EOF: connection reset", got)
		})
	})
}

func TestSafeTransportErrorKeepsSDKRetry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文の読み取りと接続の失敗を、SDK は元のエラーと同じく再試行する", func(t *testing.T) {
			t.Parallel()

			standard := retry.NewStandard()
			for _, cause := range []error{
				xerrors.Wrap(io.ErrUnexpectedEOF, peerText+" connection reset"),
				refusedDial(),
			} {
				require.True(t, standard.IsErrorRetryable(&smithy.DeserializationError{Err: cause}))
				assert.True(t, standard.IsErrorRetryable(&smithy.DeserializationError{Err: SafeTransportError(cause)}))
			}
		})
	})
}

func Test_classifiedText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類の分かるエラーは、その文と true を返す", func(t *testing.T) {
			t.Parallel()

			got, ok := classifiedText(&net.DNSError{Name: peerText, IsNotFound: true})

			assert.True(t, ok)
			assert.Equal(t, "dns lookup failed (host not found)", got)
		})

		t.Run("エラーが自分で名乗る種類は使わない", func(t *testing.T) {
			t.Parallel()

			got, ok := classifiedText(&selfNamedError{error: errTestRoundTrip})

			assert.False(t, ok)
			assert.Equal(t, "unrecognized error (*httpclient.selfNamedError)", got)
		})
	})
}

func Test_errorSanitizingRoundTripper_RoundTrip(t *testing.T) {
	t.Parallel()

	send := func(t *testing.T, inner http.RoundTripper) (*http.Response, error) {
		t.Helper()

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
		require.NoError(t, err)
		return errorSanitizingRoundTripper{inner: inner}.RoundTrip(req)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答の本文の読み取りのエラーも替える", func(t *testing.T) {
			t.Parallel()

			resp, err := send(t, respondRoundTripper{resp: &http.Response{
				StatusCode: http.StatusOK, Body: failingBody{text: "body", err: xerrors.New(peerText)},
			}})
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })

			got, err := io.ReadAll(resp.Body)

			assert.Equal(t, "body", string(got))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), peerText)
		})

		t.Run("101 の本文は、書き込めるように同じ値のまま返す", func(t *testing.T) {
			t.Parallel()

			body := failingBody{err: errTestRoundTrip}

			resp, err := send(t, respondRoundTripper{resp: &http.Response{StatusCode: http.StatusSwitchingProtocols, Body: body}})

			require.NoError(t, err)
			assert.Equal(t, body, resp.Body)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない応答の中身を、エラーの文に残さない", func(t *testing.T) {
			t.Parallel()

			for _, response := range []string{malformedResponse, malformedTrailer} {
				err := sendTo(t, newRawServer(t, response))

				require.Error(t, err)
				assert.NotContains(t, err.Error(), peerText)
			}
		})
	})
}

func Test_errorSanitizingBody_Read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めたバイト数と、終わりを表す値は変えない", func(t *testing.T) {
			t.Parallel()

			buf := make([]byte, 8)
			for _, end := range []error{io.EOF, io.ErrUnexpectedEOF} {
				n, err := errorSanitizingBody{inner: failingBody{text: "body", err: end}}.Read(buf)

				assert.Equal(t, len("body"), n)
				assert.Equal(t, end, err)
			}
		})
	})
}

func Test_errorSanitizingBody_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じるときのエラーも文を替え、成功は nil のまま返す", func(t *testing.T) {
			t.Parallel()

			err := errorSanitizingBody{inner: failingBody{err: xerrors.New(peerText)}}.Close()

			require.Error(t, err)
			assert.NotContains(t, err.Error(), peerText)
			require.NoError(t, errorSanitizingBody{inner: failingBody{}}.Close())
		})
	})
}

func TestPlaintextResponseErrorPerPhase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("平文の応答を示すエラーは、送信では同じ値を返し、本文では固定の文に替える", func(t *testing.T) {
			t.Parallel()

			plaintext := tls.RecordHeaderError{Msg: peerText, RecordHeader: [5]byte{'H', 'T', 'T', 'P', '/'}}

			resp, sendErr := errorSanitizingRoundTripper{inner: respondRoundTripper{err: plaintext}}.RoundTrip(nil)
			if resp != nil {
				_ = resp.Body.Close()
			}
			_, readErr := errorSanitizingBody{inner: failingBody{err: plaintext}}.Read(nil)

			assert.Equal(t, plaintext, sendErr)
			require.EqualError(t, readErr, "tls: invalid record header")
		})
	})
}

func Test_isPlaintextResponse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("平文の HTTP の応答を受けた、包んでいない値だけ true を返す", func(t *testing.T) {
			t.Parallel()

			plaintext := tls.RecordHeaderError{RecordHeader: [5]byte{'H', 'T', 'T', 'P', '/'}}

			assert.True(t, isPlaintextResponse(plaintext))
			assert.False(t, isPlaintextResponse(xerrors.Wrap(plaintext, "dial")))
			assert.False(t, isPlaintextResponse(tls.RecordHeaderError{Msg: peerText}))
			assert.False(t, isPlaintextResponse(errTestRoundTrip))
		})
	})
}

func Test_alreadySafeText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれていても、替えてある文を返す", func(t *testing.T) {
			t.Parallel()

			got, ok := alreadySafeText(&url.Error{Op: "Get", URL: peerText, Err: NewSafeError("safe", errTestRoundTrip)})

			assert.True(t, ok)
			assert.Equal(t, "safe", got)
		})

		t.Run("替えていないエラーは false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := alreadySafeText(errTestRoundTrip)

			assert.False(t, ok)
		})
	})
}

func Test_opErrorText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("OS が接続を断ったときの文は変わらない", func(t *testing.T) {
			t.Parallel()

			err := refusedDial()

			got, ok := opErrorText(err)

			assert.True(t, ok)
			assert.Equal(t, err.Error(), got)
		})

		t.Run("送信元と宛先のある読み取りの文は変わらない", func(t *testing.T) {
			t.Parallel()

			err := &net.OpError{
				Op: "read", Net: "tcp", Err: syscall.ECONNRESET,
				Source: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1000},
				Addr:   &net.TCPAddr{IP: net.IPv6loopback, Port: 2000},
			}

			got, _ := opErrorText(err)

			assert.Equal(t, err.Error(), got)
		})

		t.Run("知らない語、名前の宛先、名前解決の対象は残さない", func(t *testing.T) {
			t.Parallel()

			got, _ := opErrorText(&net.OpError{
				Op: peerText, Net: peerText, Addr: &net.UnixAddr{Name: peerText}, Err: &net.DNSError{Name: peerText},
			})

			assert.Equal(t, "network: dns lookup failed", got)
		})

		t.Run("原因の無いエラーは false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := opErrorText(&net.OpError{Op: "dial"})

			assert.False(t, ok)
		})
	})
}

func Test_isAlertText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TLS の alert の文と全部が同じときだけ true", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isAlertText(tls.AlertError(0).Error()))
			assert.True(t, isAlertText(tls.AlertError(255).Error()))
			assert.False(t, isAlertText(tls.AlertError(40).Error()+peerText))
		})
	})
}

func Test_addressText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数字の宛先だけを、zone を除いて返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "[fe80::1]:80", addressText(&net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 80, Zone: peerText}))
			assert.Empty(t, addressText(&net.UnixAddr{Name: peerText}))
			assert.Empty(t, addressText(nil))
		})
	})
}

func Test_networkWords(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準ライブラリの操作と network の名前は残す", func(t *testing.T) {
			t.Parallel()

			for _, op := range []string{"dial", "read", "write", "close", "set", "remote error", "local error"} {
				got, _ := opErrorText(&net.OpError{Op: op, Net: "tcp", Err: io.EOF})
				assert.Equal(t, op+" tcp: EOF", got)
			}
			for _, network := range []string{"tcp", "tcp4", "tcp6", "udp", "udp4", "udp6"} {
				got, _ := opErrorText(&net.OpError{Op: "dial", Net: network, Err: io.EOF})
				assert.Equal(t, "dial "+network+": EOF", got)
			}
		})
	})
}

func Test_blockedText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数字の宛先の拒否は、いまの文のまま返す", func(t *testing.T) {
			t.Parallel()

			for _, address := range []string{"127.0.0.1:80", "240.0.0.1:80", "[fe80::1]:80", "[::ffff:127.0.0.1]:80"} {
				err := checkDestination(address, false)

				got, ok := blockedText(err)

				assert.True(t, ok)
				assert.Equal(t, err.Error(), got)
			}
		})

		t.Run("数字でない宛先と zone は残さない", func(t *testing.T) {
			t.Parallel()

			named, _ := blockedText(checkDestination(peerText+":80", false))
			malformed, _ := blockedText(checkDestination(peerText, false))
			zoned, _ := blockedText(&blockedDestinationError{
				cause: errSSRFBlockedAddress, addr: netip.MustParseAddr("fe80::1%" + peerText),
			})

			assert.Equal(t, errSSRFUnparsableAddress.Error(), named)
			assert.Equal(t, malformedAddress, malformed)
			assert.Equal(t, "fe80::1: "+errSSRFBlockedAddress.Error(), zoned)
		})
	})
}

func Test_fixedText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧の文と全部が同じときだけ true を返す", func(t *testing.T) {
			t.Parallel()

			for _, text := range []string{
				"operation was canceled", "i/o timeout", "use of closed network connection",
				"http: server closed idle connection", "http2: client connection lost",
				"net/http: TLS handshake timeout", "net/http: request canceled while waiting for connection",
				"net/http: timeout awaiting response headers",
			} {
				got, ok := fixedText(xerrors.New(text))
				assert.True(t, ok, text)
				assert.Equal(t, text, got)
			}

			_, ok := fixedText(xerrors.New(peerText + " i/o timeout"))
			assert.False(t, ok)
		})
	})
}

func Test_dnsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホスト名を残さず、見つからないと期限切れを分ける", func(t *testing.T) {
			t.Parallel()

			notFound, _ := dnsText(&net.DNSError{Name: peerText, IsNotFound: true})
			timeout, _ := dnsText(&net.DNSError{Name: peerText, IsTimeout: true})
			other, _ := dnsText(&net.DNSError{Name: peerText, Err: peerText})
			_, ok := dnsText(errTestRoundTrip)

			assert.Equal(t, "dns lookup failed (host not found)", notFound)
			assert.Equal(t, "dns lookup failed (timeout)", timeout)
			assert.Equal(t, "dns lookup failed", other)
			assert.False(t, ok)
		})
	})
}

func Test_tlsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("証明書のエラーは、名前を残さず種類を分ける", func(t *testing.T) {
			t.Parallel()

			check := func(want string, err error) {
				got, ok := tlsText(&tls.CertificateVerificationError{Err: err})
				assert.True(t, ok)
				assert.Equal(t, want, got)
			}

			check("tls: certificate is not valid for the host",
				x509.HostnameError{Certificate: &x509.Certificate{}, Host: peerText})
			check("tls: certificate signed by unknown authority", x509.UnknownAuthorityError{})
			check("tls: certificate has expired or is not yet valid",
				x509.CertificateInvalidError{Reason: x509.Expired, Detail: peerText})
			check("tls: certificate is invalid",
				x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign, Detail: peerText})
			check("tls: certificate is invalid", xerrors.New(peerText))
		})

		t.Run("alert は TLS の文を、読めない見出しは固定の文を返す", func(t *testing.T) {
			t.Parallel()

			header := tls.RecordHeaderError{Msg: peerText}

			alertText, _ := tlsText(tls.AlertError(40))
			headerText, _ := tlsText(header)

			assert.Equal(t, tls.AlertError(40).Error(), alertText)
			assert.Equal(t, "tls: invalid record header", headerText)
		})

		t.Run("接続の相手が送った alert の文を残す", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewUnstartedServer(http.NotFoundHandler())
			srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAnyClientCert}
			srv.StartTLS()
			t.Cleanup(srv.Close)
			conn, err := (&tls.Dialer{Config: &tls.Config{
				MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12, RootCAs: rootsOf(srv),
			}}).DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
			if err == nil {
				_ = conn.Close()
			}

			require.Error(t, err)
			got, _ := SafeTransportText(err)
			assert.Equal(t, err.Error(), got)
		})

		t.Run("TLS と関係のないエラーは false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := tlsText(errTestRoundTrip)

			assert.False(t, ok)
		})
	})
}

// rootsOf は、srv の証明書だけを信頼する一覧を返します。
func rootsOf(srv *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

func Test_errnoText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("OS の呼び出しの名前と、OS の文を残す", func(t *testing.T) {
			t.Parallel()

			got, ok := errnoText(refusedDial().Err)

			assert.True(t, ok)
			assert.Equal(t, "connect: "+syscall.ECONNREFUSED.Error(), got)
		})

		t.Run("知らない前置きは残さない", func(t *testing.T) {
			t.Parallel()

			got, ok := errnoText(xerrors.Wrap(syscall.ECONNRESET, peerText))

			assert.True(t, ok)
			assert.Equal(t, syscall.ECONNRESET.Error(), got)
		})

		t.Run("OS のエラーでなければ false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := errnoText(errTestRoundTrip)

			assert.False(t, ok)
		})
	})
}

func Test_sentinelText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれた固定のエラーは、前置きを除いた文にする", func(t *testing.T) {
			t.Parallel()

			for _, reason := range []error{
				context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF, io.EOF, net.ErrClosed,
			} {
				got, ok := sentinelText(xerrors.Wrap(reason, peerText))
				assert.True(t, ok)
				assert.Equal(t, reason.Error(), got)
			}

			_, ok := sentinelText(errTestRoundTrip)
			assert.False(t, ok)
		})
	})
}
