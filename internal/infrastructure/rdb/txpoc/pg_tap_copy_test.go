package txpoc

import (
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forwardCopyData は、受け入れられた COPY のデータ 1 つを server へ送り、観測した出来事の種類を返します。
func forwardCopyData(server net.Conn) []string {
	c := &tapConn{
		tap: &PGTap{stopped: make(chan struct{})}, server: server,
		copyReply: make(chan bool, 1), gone: make(chan struct{}), left: make(chan struct{}), copyAccepted: true,
	}
	messages := make(chan tapMessage, 1)
	messages <- tapMessage{typ: 'd', raw: []byte{'d', 0, 0, 0, 5, 'x'}}
	close(messages)
	c.clientToServer(messages)
	var kinds []string
	for _, e := range c.tap.events {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func TestPgPoCTapCopyForwarded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB へ送れたデータは、転送として残る", func(t *testing.T) {
			t.Parallel()
			near, far := net.Pipe()
			go func() { _, _ = io.Copy(io.Discard, far) }()
			t.Cleanup(func() { _ = near.Close() })
			assert.Equal(t, []string{tapKindCopyData}, forwardCopyData(near))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB へ送れなかったデータは、転送として残らない", func(t *testing.T) {
			t.Parallel()
			near, _ := net.Pipe()
			require.NoError(t, near.Close())
			assert.Empty(t, forwardCopyData(near))
		})
	})
}
