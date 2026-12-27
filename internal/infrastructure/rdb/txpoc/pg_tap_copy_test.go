package txpoc

import (
	"io"
	"net"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// acceptedCopy は、DB が COPY を受け入れた後の接続です。
func acceptedCopy(server net.Conn) *tapConn {
	return &tapConn{
		tap: &PGTap{stopped: make(chan struct{})}, server: server, forwarding: make(chan struct{}, 1),
		copyReply: make(chan bool, 1), gone: make(chan struct{}), left: make(chan struct{}), copyAccepted: true,
	}
}

func sendCopyData(c *tapConn) {
	messages := make(chan tapMessage, 1)
	messages <- tapMessage{typ: 'd', raw: []byte{'d', 0, 0, 0, 5, 'x'}}
	close(messages)
	c.clientToServer(messages)
}

func observedKinds(c *tapConn) []string {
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
			c := acceptedCopy(near)
			sendCopyData(c)
			assert.Equal(t, []string{tapKindCopyData}, observedKinds(c))
		})

		t.Run("送っている間に応答の終わりが届いても、転送として残る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				near, far := net.Pipe()
				c := acceptedCopy(near)
				go sendCopyData(c)
				synctest.Wait()
				go c.receive('Z', nil)
				synctest.Wait()
				_, err := io.ReadFull(far, make([]byte, messageHeaderLen+1))
				require.NoError(t, err)
				synctest.Wait()
				assert.Equal(t, []string{tapKindCopyData}, observedKinds(c))
				assert.False(t, c.copyAccepted)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB へ送れなかったデータは、転送として残らない", func(t *testing.T) {
			t.Parallel()
			near, _ := net.Pipe()
			require.NoError(t, near.Close())
			c := acceptedCopy(near)
			sendCopyData(c)
			assert.Empty(t, observedKinds(c))
		})
	})
}
