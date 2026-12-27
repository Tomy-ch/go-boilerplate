package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go-boilerplate/pkg/fs"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// controlHeader は、転送で外す対象ではないヘッダの代表です。
const controlHeader = "X-Control"

// redirectHop は、転送の 1 区間でサーバーに届いたヘッダです。
type redirectHop struct {
	server string
	header http.Header
}

// redirectServers は、届いたヘッダを順に記録しながら、決めた順に転送する 2 台のサーバーです。
type redirectServers struct {
	mu    sync.Mutex
	hops  []redirectHop
	route []string
	urls  map[string]string
}

// setRedirectHeaders は、転送で外す対象のヘッダと対照のヘッダを req へ設定します。値はヘッダ名と同じ文字列です。
func setRedirectHeaders(req *http.Request) {
	for _, name := range sensitiveRedirectHeaders {
		req.Header.Set(name, name)
	}
	req.Header.Set(controlHeader, controlHeader)
}

// renderHeader は、ヘッダの名前と全部の値を 1 つの文字列にします。
func renderHeader(name string, values ...string) string {
	return name + "=" + strings.Join(values, "|")
}

// newRedirectServers は、route に並べたサーバー（a / b）を status で順に転送し、最後に 204 を返す 2 台を起動します。
func newRedirectServers(t *testing.T, status int, route ...string) *redirectServers {
	t.Helper()

	s := &redirectServers{route: route, urls: make(map[string]string)}
	start := func(name string) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next := s.record(name, r.Header)
			if next == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Location", next)
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)

		s.mu.Lock()
		defer s.mu.Unlock()
		s.urls[name] = srv.URL
	}
	start("a")
	start("b")

	return s
}

// record は、届いたヘッダを記録し、次に向かわせる URL を返します（最後なら空文字列）。
func (s *redirectServers) record(server string, header http.Header) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.hops = append(s.hops, redirectHop{server: server, header: header.Clone()})
	if len(s.hops) >= len(s.route) {
		return ""
	}
	return s.urls[s.route[len(s.hops)]]
}

// delivered は、client で最初のサーバーへ送り、区間ごとに「サーバー名:届いた対象と対照のヘッダとその値」を返します。
func (s *redirectServers) delivered(t *testing.T, client interface {
	Do(req *http.Request) (*http.Response, error)
},
) []string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.urls[s.route[0]], strings.NewReader("body"))
	require.NoError(t, err)
	setRedirectHeaders(req)
	resp, err := client.Do(req)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	s.mu.Lock()
	defer s.mu.Unlock()
	got := make([]string, 0, len(s.hops))
	for _, hop := range s.hops {
		names := make([]string, 0, len(sensitiveRedirectHeaders)+1)
		for _, name := range append([]string{controlHeader}, sensitiveRedirectHeaders...) {
			if values := hop.header.Values(name); len(values) > 0 {
				names = append(names, renderHeader(name, values...))
			}
		}
		got = append(got, hop.server+":"+strings.Join(names, ","))
	}
	return got
}

func TestOutboundHTTPClientRedirectHeaders(t *testing.T) {
	t.Parallel()

	only := ":" + renderHeader(controlHeader, controlHeader)
	rendered := make([]string, 0, len(sensitiveRedirectHeaders)+1)
	rendered = append(rendered, only)
	for _, name := range sensitiveRedirectHeaders {
		rendered = append(rendered, renderHeader(name, name))
	}
	all := strings.Join(rendered, ",")

	// deliver は、こちらの client と SDK 既定の client に同じ転送を通し、届いたヘッダが同じことを確かめて返します。
	deliver := func(t *testing.T, status int, route ...string) []string {
		t.Helper()

		got := newRedirectServers(t, status, route...).delivered(t, NewDisabledOutboundHTTPClient(true))
		want := newRedirectServers(t, status, route...).delivered(t, awshttp.NewBuildableClient())
		require.Equal(t, want, got, "SDK 既定のクライアントと、届くヘッダが違う")

		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("307 で別のホストへ離れた後は、元のホストへ戻っても外したままにする", func(t *testing.T) {
			t.Parallel()

			got := deliver(t, http.StatusTemporaryRedirect, "a", "b", "a")

			assert.Equal(t, []string{"a" + all, "b" + only, "a" + only}, got)
		})

		t.Run("308 で別のホストへ離れた後は、同じホストが続いても外したままにする", func(t *testing.T) {
			t.Parallel()

			got := deliver(t, http.StatusPermanentRedirect, "a", "b", "b")

			assert.Equal(t, []string{"a" + all, "b" + only, "b" + only}, got)
		})

		t.Run("307 で同じホストに留まる間は外さない", func(t *testing.T) {
			t.Parallel()

			got := deliver(t, http.StatusTemporaryRedirect, "a", "a")

			assert.Equal(t, []string{"a" + all, "a" + all}, got)
		})

		t.Run("308 で同じホストに留まる間は外さない", func(t *testing.T) {
			t.Parallel()

			got := deliver(t, http.StatusPermanentRedirect, "a", "a")

			assert.Equal(t, []string{"a" + all, "a" + all}, got)
		})
	})
}

func Test_sensitiveRedirectHeaders(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("AWS SDK のソースにある一覧と同じである", func(t *testing.T) {
			t.Parallel()

			var file string
			awshttp.NewBuildableClient().WithTransportOptions(func(*http.Transport) {
				_, file, _, _ = runtime.Caller(1)
			})
			require.NotEmpty(t, file, "SDK のソースの場所を得られない")

			source, err := fs.OS{}.ReadFile(file)
			require.NoError(t, err, "SDK のソースを読めない（-trimpath を付けたビルドでは読めない）")

			assert.ElementsMatch(t, sdkSensitiveRedirectHeaders(t, string(source)), sensitiveRedirectHeaders,
				"SDK の一覧が変わった。sensitiveRedirectHeaders を合わせること")
		})
	})
}

// sdkSensitiveRedirectHeaders は、SDK のソースから、転送で外すヘッダの一覧を取り出します。
func sdkSensitiveRedirectHeaders(t *testing.T, source string) []string {
	t.Helper()

	_, rest, found := strings.Cut(source, "var sensitiveRedirectHeaders = []string{\n")
	require.True(t, found, "SDK のソースに sensitiveRedirectHeaders が無い（SDK の作りが変わった）")
	block, _, closed := strings.Cut(rest, "\n}")
	require.True(t, closed, "sensitiveRedirectHeaders の終わりが見つからない")

	var names []string
	for line := range strings.SplitSeq(block, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		name, err := strconv.Unquote(strings.TrimSuffix(line, ","))
		require.NoError(t, err, "一覧の行を読めない: %s", line)
		names = append(names, name)
	}
	require.NotEmpty(t, names, "SDK の一覧が空である")

	return names
}
