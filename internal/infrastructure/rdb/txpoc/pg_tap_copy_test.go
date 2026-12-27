package txpoc

import (
	"io"
	"net"
	"testing"
	"testing/synctest"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// copyDataEvent は、acceptedCopy の接続と文で残るはずの、転送の記録です。
var copyDataEvent = pgverify.Event{Attempt: 1, ConnSeq: 2, OpSeq: 7, Kind: tapKindCopyData}

// acceptedCopy は、DB が COPY を受け入れた後の接続です。
func acceptedCopy(server net.Conn) *tapConn {
	return &tapConn{
		tap: &PGTap{stopped: make(chan struct{})}, server: server, seq: 2, pending: []tapOp{{seq: 7}},
		copyReply: make(chan bool, 1), gone: make(chan struct{}), left: make(chan struct{}), copyAccepted: true,
	}
}

func sendCopyData(c *tapConn) {
	messages := make(chan tapMessage, 1)
	messages <- tapMessage{typ: 'd', raw: []byte{'d', 0, 0, 0, 5, 'x'}}
	close(messages)
	c.clientToServer(messages)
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
			assert.Equal(t, []pgverify.Event{copyDataEvent}, c.tap.events)
		})

		t.Run("送っている間に応答の終わりが届いても、転送として残る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				near, far := net.Pipe()
				c := acceptedCopy(near)
				go sendCopyData(c)
				synctest.Wait()
				c.observeServer('Z', nil)
				_, err := io.ReadFull(far, make([]byte, messageHeaderLen+1))
				require.NoError(t, err)
				synctest.Wait()
				assert.Equal(t, []pgverify.Event{copyDataEvent}, c.tap.events)
				assert.False(t, c.copyAccepted)
				assert.Empty(t, c.pending)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送っている間に数えると、送れたかが決まるまで待ち、決まらなければ残さずに返る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				near, far := net.Pipe()
				c := acceptedCopy(near)
				go sendCopyData(c)
				synctest.Wait()
				w := c.tap.Since(PGTapMark{})
				assert.True(t, w.Unsettled)
				assert.Empty(t, w.Events)

				got := make(chan PGWindow, 1)
				go func() { got <- c.tap.Since(PGTapMark{}) }()
				synctest.Wait()
				_, err := io.ReadFull(far, make([]byte, messageHeaderLen+1))
				require.NoError(t, err)
				w = <-got
				assert.False(t, w.Unsettled)
				require.Len(t, w.Events, 1)
				assert.Equal(t, tapKindCopyData, w.Events[0].Kind)
			})
		})

		t.Run("DB へ送れなかったデータは、転送として残らない", func(t *testing.T) {
			t.Parallel()
			near, _ := net.Pipe()
			require.NoError(t, near.Close())
			c := acceptedCopy(near)
			sendCopyData(c)
			assert.Empty(t, c.tap.events)
		})
	})
}
