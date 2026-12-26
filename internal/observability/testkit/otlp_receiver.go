package testkit

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// OTLPReceiver は、OTLP/HTTP の送信を受けて、届いたパスを記録するテスト用の受信口です。
type OTLPReceiver struct {
	server *httptest.Server

	mu    sync.Mutex
	paths map[string]struct{}
}

// NewOTLPReceiver は、テスト終了時に閉じる OTLPReceiver を起動します。
func NewOTLPReceiver(t *testing.T) *OTLPReceiver {
	t.Helper()

	r := &OTLPReceiver{paths: map[string]struct{}{}}
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.paths[req.URL.Path] = struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r.server.Close)

	return r
}

// URL は、送信先に設定する URL を返します。
func (r *OTLPReceiver) URL() string { return r.server.URL }

// Paths は、1 回以上届いたパスを昇順で返します。
func (r *OTLPReceiver) Paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	paths := make([]string, 0, len(r.paths))
	for p := range r.paths {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	return paths
}
