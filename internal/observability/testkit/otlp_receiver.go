package testkit

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// OTLPReceiver は、OTLP/HTTP の送信を受けて、届いたパスと本文を記録するテスト用の受信口です。
type OTLPReceiver struct {
	server *httptest.Server

	mu     sync.Mutex
	bodies map[string][][]byte
}

// NewOTLPReceiver は、テスト終了時に閉じる OTLPReceiver を起動します。
func NewOTLPReceiver(t *testing.T) *OTLPReceiver {
	t.Helper()

	r := &OTLPReceiver{bodies: map[string][][]byte{}}
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.bodies[req.URL.Path] = append(r.bodies[req.URL.Path], body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r.server.Close)

	return r
}

// URL は、送信先に設定する URL を返します。
func (r *OTLPReceiver) URL() string { return r.server.URL }

// Paths は、1 回以上届いたパスを昇順で返します。
func (r *OTLPReceiver) Paths() []string { return r.PathsContaining("") }

// PathsContaining は、生の本文に part を含む送信が 1 回以上届いたパスを昇順で返します。
func (r *OTLPReceiver) PathsContaining(part string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	paths := make([]string, 0, len(r.bodies))
	for p, bodies := range r.bodies {
		if slices.ContainsFunc(bodies, func(b []byte) bool { return bytes.Contains(b, []byte(part)) }) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)

	return paths
}
