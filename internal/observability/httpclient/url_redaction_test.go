package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"testing"

	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// errTestRoundTrip は、委譲先 RoundTripper のエラー伝播を検証するためのセンチネルです。
var errTestRoundTrip = xerrors.New("round trip failed")

// captureRoundTripper は、委譲先へ渡された Request を捕捉するテスト用 RoundTripper です。
// err を設定するとそのエラーを返し、委譲先のエラーがそのまま伝播することを検証できます。
type captureRoundTripper struct {
	gotReq *http.Request
	err    error
}

// capturingSpanExporter は、終了した span を捕捉するテスト用 SpanExporter です。
type capturingSpanExporter struct {
	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

func (c *captureRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	c.gotReq = req
	if c.err != nil {
		return nil, c.err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
}

func TestRedactURLError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URL だけを直した新しい値を返し、渡した値は変えない", func(t *testing.T) {
			t.Parallel()

			original := &url.Error{Op: "Get", URL: "https://api.example.com/rates?mark=querymark", Err: errTestRoundTrip}

			got := RedactURLError(original)

			assert.Equal(t, "Get", got.Op)
			assert.Equal(t, "https://api.example.com/rates", got.URL)
			require.ErrorIs(t, got, errTestRoundTrip)
			assert.NotContains(t, got.Error(), errTestRoundTrip.Error())
			assert.Equal(t, "https://api.example.com/rates?mark=querymark", original.URL)
		})

		t.Run("解釈できない Location の原因は、値を含まない固定のエラーに替える", func(t *testing.T) {
			t.Parallel()

			got := RedactURLError(&url.Error{
				Op:  "Get",
				URL: "https://api.example.com/rates",
				Err: xerrors.New(`failed to parse Location header "http://example.com/%zz": invalid URL escape`),
			})

			assert.Equal(t, errUnparsableLocation, got.Err)
		})

		t.Run("同じ語を途中に含むだけの原因は、Location のエラーにしない", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.New(`malformed: failed to parse Location header "x"`)

			got := RedactURLError(&url.Error{Op: "Get", URL: "https://api.example.com", Err: cause})

			require.NotErrorIs(t, got, errUnparsableLocation)
			require.ErrorIs(t, got, cause)
		})

		t.Run("原因の無い値も、そのまま直す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, RedactURLError(&url.Error{Op: "Get", URL: "https://api.example.com"}).Err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		redacted := func(rawURL string) string {
			return RedactURLError(&url.Error{Op: "Get", URL: rawURL}).URL
		}

		t.Run("名前に区切りの文字を含み、userinfo として読めないURLはupstreamを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "upstream", redacted("https://user/mark:***@api.example.com/rates"))
			assert.Equal(t, "upstream", redacted("https://user?mark:***@api.example.com/rates"))
		})

		t.Run("userinfo の終わりが決まらない URL はupstreamを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "upstream", redacted("https://a@b/mark:***@api.example.com/rates"))
			assert.Equal(t, "upstream", redacted("https://a@b?mark:***@api.example.com/rates"))
			assert.Equal(t, "upstream", redacted("https://a@b#mark:***@api.example.com/rates"))
			assert.Equal(t, "upstream", redacted("https://a:***@b/mark:***@api.example.com/rates"))
		})

		t.Run("http.Client が返すエラーの URL も、同じ規則で直す", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{"a@b/usermark", "a@b?usermark", "a@b#usermark", "a:***@b/usermark"} {
				target := url.URL{Scheme: "http", User: url.UserPassword(name, "x"), Host: "api.example.com", Path: "/rates"}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target.String(), nil)
				require.NoError(t, err)

				resp, err := (&http.Client{Transport: &captureRoundTripper{err: errTestRoundTrip}}).Do(req)

				if resp != nil {
					_ = resp.Body.Close()
				}
				var urlErr *url.Error
				require.True(t, xerrors.As(err, &urlErr))
				assert.Equal(t, "upstream", RedactURLError(urlErr).URL)
			}
		})
	})
}

func TestRedactURL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クエリ_userinfo_fragmentを除去しscheme_host_pathを残す", func(t *testing.T) {
			t.Parallel()

			u := url.URL{
				Scheme: "https", User: url.UserPassword("usermark", "x"), Host: "api.example.com",
				Path: "/rates", RawQuery: "mark=querymark", Fragment: "fragmentmark",
			}

			assert.Equal(t, "https://api.example.com/rates", RedactURL(u.String()))
		})

		t.Run("クエリの中の文字は、残す host と path に影響しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "https://api.example.com/rates", RedactURL("https://api.example.com/rates?mark=:***@"))
		})

		t.Run("パスワードを伏せた userinfo も除去する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "https://api.example.com/rates", RedactURL("https://usermark:***@api.example.com/rates"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パース不能なURLはupstreamを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "upstream", RedactURL("://not a url\x7f"))
		})

		t.Run("host の無い値はupstreamを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "upstream", RedactURL("mailto:mark"))
			assert.Equal(t, "upstream", RedactURL("mark text"))
			assert.Equal(t, "upstream", RedactURL(""))
		})
	})
}

func Test_hasClearUserinfo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("伏せた印が無いか、authority の中に 1 つだけあれば true", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasClearUserinfo("https://api.example.com/rates"))
			assert.True(t, hasClearUserinfo("https://user@api.example.com/rates"))
			assert.True(t, hasClearUserinfo("https://user:***@api.example.com"))
			assert.True(t, hasClearUserinfo("https://user:***@api.example.com/rates"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印が authority の外にあるか、2 つ以上あれば false", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasClearUserinfo("https://a@b/c:***@api.example.com/rates"))
			assert.False(t, hasClearUserinfo("https://a:***@b:***@api.example.com/rates"))
		})
	})
}

func Test_spanURLRedactingRoundTripper_RoundTrip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クエリとフラグメントをctxへ退避しinnerへ渡すURLからは除去する", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := spanURLRedactingRoundTripper{inner: captured}
			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/search?token=secret&postalCode=1000001#sess=abc", nil,
			)
			require.NoError(t, err)

			_, err = rt.RoundTrip(req)

			require.NoError(t, err)
			// inner（otelhttp）へ渡る URL はクエリ・フラグメント無し＝span の url.full にどちらも乗らない。
			assert.Empty(t, captured.gotReq.URL.RawQuery)
			assert.Empty(t, captured.gotReq.URL.Fragment)
			// 実クエリ・フラグメントは ctx に退避され、後段の復元に使える。
			parts, ok := captured.gotReq.Context().Value(spanQueryRedactionKey{}).(redactedURLParts)
			require.True(t, ok)
			assert.Equal(t, "token=secret&postalCode=1000001", parts.rawQuery)
			assert.Equal(t, "sess=abc", parts.fragment)
			// caller の Request は破壊しない。
			assert.Equal(t, "token=secret&postalCode=1000001", req.URL.RawQuery)
			assert.Equal(t, "sess=abc", req.URL.Fragment)
		})

		t.Run("クエリもフラグメントも無いRequestはそのままinnerへ渡す", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := spanURLRedactingRoundTripper{inner: captured}
			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/search", nil,
			)
			require.NoError(t, err)

			_, err = rt.RoundTrip(req)

			require.NoError(t, err)
			assert.Empty(t, captured.gotReq.URL.RawQuery)
			assert.Nil(t, captured.gotReq.Context().Value(spanQueryRedactionKey{}))
		})

		t.Run("URLがnilならそのままinnerへ渡しpanicしない", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := spanURLRedactingRoundTripper{inner: captured}
			req := &http.Request{Method: http.MethodGet, Header: make(http.Header)}

			_, err := rt.RoundTrip(req.WithContext(context.Background()))

			require.NoError(t, err)
			assert.Nil(t, captured.gotReq.URL)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("innerのエラーをそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			wantErr := errTestRoundTrip
			captured := &captureRoundTripper{err: wantErr}
			rt := spanURLRedactingRoundTripper{inner: captured}
			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/search?token=secret", nil,
			)
			require.NoError(t, err)

			resp, err := rt.RoundTrip(req)

			require.ErrorIs(t, err, wantErr)
			assert.Nil(t, resp)
		})
	})
}

func Test_urlSecretRestoringRoundTripper_RoundTrip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退避済みクエリとフラグメントを実送信前にURLへ復元する", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := urlSecretRestoringRoundTripper{base: captured}
			parts := redactedURLParts{rawQuery: "token=secret&postalCode=1000001", fragment: "sess=abc"}
			ctx := context.WithValue(context.Background(), spanQueryRedactionKey{}, parts)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/search", nil)
			require.NoError(t, err)

			_, err = rt.RoundTrip(req)

			require.NoError(t, err)
			assert.Equal(t, "token=secret&postalCode=1000001", captured.gotReq.URL.RawQuery)
			assert.Equal(t, "sess=abc", captured.gotReq.URL.Fragment)
		})

		t.Run("退避値が無ければURLを変更しない", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := urlSecretRestoringRoundTripper{base: captured}
			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/search", nil,
			)
			require.NoError(t, err)

			_, err = rt.RoundTrip(req)

			require.NoError(t, err)
			assert.Empty(t, captured.gotReq.URL.RawQuery)
		})

		t.Run("URLがnilなら復元せずそのままbaseへ渡しpanicしない", func(t *testing.T) {
			t.Parallel()

			captured := &captureRoundTripper{}
			rt := urlSecretRestoringRoundTripper{base: captured}
			ctx := context.WithValue(context.Background(), spanQueryRedactionKey{}, redactedURLParts{rawQuery: "token=secret"})
			req := (&http.Request{Method: http.MethodGet, Header: make(http.Header)}).WithContext(ctx)

			_, err := rt.RoundTrip(req)

			require.NoError(t, err)
			assert.Nil(t, captured.gotReq.URL)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("baseのエラーをそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			wantErr := errTestRoundTrip
			captured := &captureRoundTripper{err: wantErr}
			rt := urlSecretRestoringRoundTripper{base: captured}
			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "https://example.com/search", nil,
			)
			require.NoError(t, err)

			resp, err := rt.RoundTrip(req)

			require.ErrorIs(t, err, wantErr)
			assert.Nil(t, resp)
		})
	})
}

func (e *capturingSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = append(e.spans, spans...)
	return nil
}

func (e *capturingSpanExporter) Shutdown(context.Context) error { return nil }

func (e *capturingSpanExporter) clientSpan(t *testing.T) sdktrace.ReadOnlySpan {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.spans {
		if s.SpanKind() == trace.SpanKindClient {
			return s
		}
	}
	t.Fatal("client span not found")
	return nil
}

func (e *capturingSpanExporter) clientSpanURLFull(t *testing.T) string {
	t.Helper()
	for _, attr := range e.clientSpan(t).Attributes() {
		if attr.Key == attribute.Key("url.full") {
			return attr.Value.AsString()
		}
	}
	t.Fatal("client span has no url.full attribute")
	return ""
}

// clientSpanText は、client span から漏洩検査対象となる文字列（status 説明 + span 名 + 全属性値 + event の全属性値）を集めます。
func (e *capturingSpanExporter) clientSpanText(t *testing.T) string {
	t.Helper()
	s := e.clientSpan(t)
	var sb strings.Builder
	sb.WriteString(s.Name())
	sb.WriteString(" ")
	sb.WriteString(s.Status().Description)
	for _, attr := range s.Attributes() {
		sb.WriteString(" ")
		sb.WriteString(attr.Value.String())
	}
	for _, event := range s.Events() {
		for _, attr := range event.Attributes {
			sb.WriteString(" ")
			sb.WriteString(attr.Value.String())
		}
	}
	return sb.String()
}

func TestHTTPClientQueryRedactionKeepsRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("span_url_fullはクエリ_フラグメント無し_実リクエストはクエリを保持する", func(t *testing.T) {
			t.Parallel()

			var (
				mu         sync.Mutex
				gotRawQ    string
				serverPath string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				mu.Lock()
				gotRawQ = r.URL.RawQuery
				serverPath = r.URL.Path
				mu.Unlock()
			}))
			defer srv.Close()

			exporter := &capturingSpanExporter{}
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			transport := newHTTPClientTransport(tp, observability.NewTextMapPropagator(), permissiveDialControl)
			httpClient := &http.Client{Transport: transport.RoundTripper()}

			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, srv.URL+"/search?token=secret&postalCode=1000001#sess=abc", nil,
			)
			require.NoError(t, err)

			resp, err := httpClient.Do(req)
			require.NoError(t, err)
			_, _ = io.Copy(io.Discard, resp.Body)
			require.NoError(t, resp.Body.Close()) // otelhttp は body close で span を終了する
			require.NoError(t, tp.ForceFlush(context.Background()))

			// 実リクエストにはクエリがそのまま届く（復元が効いている。フラグメントは HTTP では送出されない）。
			mu.Lock()
			assert.Equal(t, "token=secret&postalCode=1000001", gotRawQ)
			assert.Equal(t, "/search", serverPath)
			mu.Unlock()

			// span の url.full にはクエリもフラグメントも乗らない（機微情報の漏洩を防ぐ）。
			urlFull := exporter.clientSpanURLFull(t)
			assert.NotContains(t, urlFull, "token")
			assert.NotContains(t, urlFull, "secret")
			assert.NotContains(t, urlFull, "postalCode")
			assert.NotContains(t, urlFull, "sess")
			assert.Equal(t, srv.URL+"/search", urlFull)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない応答と本文の失敗は、spanに中身を残さず、エラーとして記録する", func(t *testing.T) {
			t.Parallel()

			for _, response := range []string{malformedResponse, malformedTrailer} {
				exporter := &capturingSpanExporter{}
				tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
				t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
				client := NewOutboundHTTPClient(NewHTTPClientTransport(tp, observability.NewTextMapPropagator()), true)
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, newRawServer(t, response), nil)
				require.NoError(t, err)

				resp, err := client.Do(req)
				if err == nil {
					_, err = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
				}

				require.Error(t, err)
				assert.Equal(t, codes.Error, exporter.clientSpan(t).Status().Code)
				assert.NotContains(t, exporter.clientSpanText(t), peerText)
			}
		})

		t.Run("接続失敗時もエラーspanにクエリが乗らない", func(t *testing.T) {
			t.Parallel()

			// dial control で接続を断り、transport 層のエラー（*net.OpError）を発生させる。
			// otelhttp は err.Error() を span status へ記録するため、そこにクエリが漏れないことを検証する。
			refuse := func(context.Context, string, string, syscall.RawConn) error { return errTestRoundTrip }

			exporter := &capturingSpanExporter{}
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			transport := newHTTPClientTransport(tp, observability.NewTextMapPropagator(), func(bool) dialControl { return refuse })
			httpClient := &http.Client{Transport: transport.RoundTripper()}

			req, err := http.NewRequestWithContext(
				context.Background(), http.MethodGet, "http://127.0.0.1/search?token=secret&postalCode=1000001", nil,
			)
			require.NoError(t, err)

			resp, err := httpClient.Do(req)
			require.ErrorIs(t, err, errTestRoundTrip)
			assert.Nil(t, resp)
			require.NoError(t, tp.ForceFlush(context.Background()))

			leakText := exporter.clientSpanText(t)
			assert.NotContains(t, leakText, "token")
			assert.NotContains(t, leakText, "secret")
			assert.NotContains(t, leakText, "postalCode")
		})
	})
}
