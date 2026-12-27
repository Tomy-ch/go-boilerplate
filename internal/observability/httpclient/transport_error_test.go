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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingBody は、読み取りと Close の両方で err を返す本文です。
type failingBody struct {
	text string
	err  error
}

func (b failingBody) Read(p []byte) (int, error) { return copy(p, b.text), b.err }

func (b failingBody) Close() error { return b.err }

// respondRoundTripper は、決めた応答を返す RoundTripper です。
type respondRoundTripper struct {
	resp *http.Response
	err  error
}

func (rt respondRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return rt.resp, rt.err
}

// dialClosedPort は、閉じた loopback のポートへつなぎ、OS が返したエラーを返します。
func dialClosedPort(t *testing.T) error {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	_, err = (&net.Dialer{}).DialContext(t.Context(), "tcp", address)
	require.Error(t, err)
	return err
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
			for _, err := range unchangedErrors {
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

			for _, retried := range retriedTexts {
				got, ok := SafeTransportText(xerrors.New(peerText + " " + retried))

				assert.False(t, ok)
				assert.True(t, strings.HasSuffix(got, ": "+retried), got)
				assert.NotContains(t, got, peerText)
			}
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

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_, _ = io.WriteString(conn, peerText+" is not http\r\n\r\n")
			}))
			t.Cleanup(srv.Close)

			err := sendTo(t, srv.URL)

			require.Error(t, err)
			assert.NotContains(t, err.Error(), peerText)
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
			assert.NoError(t, errorSanitizingBody{inner: failingBody{}}.Close())
		})
	})
}

func Test_isRecordHeaderError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んでいない値だけ true を返す", func(t *testing.T) {
			t.Parallel()

			header := tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}

			assert.True(t, isRecordHeaderError(header))
			assert.False(t, isRecordHeaderError(xerrors.Wrap(header, "dial")))
			assert.False(t, isRecordHeaderError(errTestRoundTrip))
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

			err := dialClosedPort(t)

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

			got, ok := fixedText(xerrors.New("i/o timeout"))
			assert.True(t, ok)
			assert.Equal(t, "i/o timeout", got)

			_, ok = fixedText(xerrors.New(peerText + " i/o timeout"))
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

		t.Run("alert と読めない見出しは、固定の文をそのまま返す", func(t *testing.T) {
			t.Parallel()

			header := tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}

			alertText, _ := tlsText(tls.AlertError(40))
			headerText, _ := tlsText(header)

			assert.Equal(t, tls.AlertError(40).Error(), alertText)
			assert.Equal(t, header.Error(), headerText)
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

			var op *net.OpError
			require.True(t, xerrors.As(dialClosedPort(t), &op))

			got, ok := errnoText(op.Err)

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

			got, ok := sentinelText(xerrors.Wrap(context.DeadlineExceeded, peerText))
			assert.True(t, ok)
			assert.Equal(t, "context deadline exceeded", got)

			_, ok = sentinelText(errTestRoundTrip)
			assert.False(t, ok)
		})
	})
}
