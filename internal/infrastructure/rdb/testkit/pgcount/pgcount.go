// Package pgcount は、試験の接続と PostgreSQL の間に入り、往復の数と、文ごとの引数の数を数えます。
package pgcount

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const (
	messageHeaderSize = 5
	startupHeaderSize = 8
	lengthSize        = 4
	int16Size         = 2

	protocolMajor     = 3
	protocolMajorBits = 16
	cancelRequestCode = 80877102

	poolPing = "-- ping\x00"
)

var (
	errUnsupportedStartup = xerrors.New("the counter relays neither TLS nor GSS connections")
	errInvalidLength      = xerrors.New("the message is shorter than its header")
)

// Counter は、中継した接続の往復と引数を数えます。数は、すべての接続の合計です。
type Counter struct {
	upstream string
	host     string
	port     int
	listener net.Listener
	wg       sync.WaitGroup

	mu     sync.Mutex
	conns  []net.Conn
	closed bool
	counts Counts
}

// Counts は、数えた結果です。
type Counts struct {
	// RoundTrips は、応答の終わりを待つ区切りを送った数です。文の準備と、BEGIN・COMMIT・ROLLBACK も数えます。
	// pgxpool が、使っていなかった接続を貸し出す前に送る確認は数えません。
	RoundTrips int
	// Binds は、引数を結んだ文ごとの引数の数で、送った順に並びます。引数の無い文は 0 です。
	Binds []int
}

// Start は、試験用の設定の PostgreSQL へつなぐ Counter を始め、試験の終わりに止めます。
// 数えたい接続は、Route を設定の編集に渡して開きます。TLS の接続は断ります。
func Start(t *testing.T) *Counter {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	var lc net.ListenConfig
	listener, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	c := &Counter{
		upstream: net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		host:     host,
		port:     port,
		listener: listener,
	}
	c.wg.Go(c.accept)
	t.Cleanup(c.stop)
	return c
}

// Route は、DB の接続先を Counter に替えます。
func (c *Counter) Route(l *config.Loader) {
	l.Database.Host, l.Database.Port = c.host, c.port
}

// Reset は、数を 0 に戻します。
func (c *Counter) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts = Counts{}
}

// Snapshot は、いまの数の写しを返します。
func (c *Counter) Snapshot() Counts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Counts{RoundTrips: c.counts.RoundTrips, Binds: slices.Clone(c.counts.Binds)}
}

func (c *Counter) stop() {
	_ = c.listener.Close()
	c.mu.Lock()
	c.closed = true
	for _, conn := range c.conns {
		_ = conn.Close()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *Counter) accept() {
	for {
		client, err := c.listener.Accept()
		if err != nil {
			return
		}
		c.wg.Go(func() { c.relay(client) })
	}
}

// track は、stop で閉じる接続に conn を加えます。止めた後なら、すぐ閉じます。
func (c *Counter) track(conn net.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = conn.Close()
	}
	c.conns = append(c.conns, conn)
}

// relay は、どちらかの側が閉じるまで中継します。片側が閉じたら、もう片側も閉じます。
func (c *Counter) relay(client net.Conn) {
	defer func() { _ = client.Close() }()
	c.track(client)

	startup, err := readStartup(client)
	if err != nil {
		return
	}
	server, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", c.upstream)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	c.track(server)

	c.wg.Go(func() {
		_, _ = io.Copy(client, server)
		_ = client.Close()
	})
	if _, err := server.Write(startup); err != nil {
		return
	}
	c.forward(client, server)
}

// forward は、クライアントのメッセージを、数えてから server へ送ります。
// 先に数えるので、結果を受け取った側は、その文を含む数を読めます。
func (c *Counter) forward(client io.Reader, server io.Writer) {
	for {
		message, err := readMessage(client)
		if err != nil {
			return
		}
		c.count(message)
		if _, err := server.Write(message); err != nil {
			return
		}
	}
}

func (c *Counter) count(message []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	body := message[messageHeaderSize:]
	switch message[0] {
	case 'S':
		c.counts.RoundTrips++
	case 'Q':
		if string(body) != poolPing {
			c.counts.RoundTrips++
		}
	case 'B':
		c.counts.Binds = append(c.counts.Binds, bindCount(body))
	}
}

// bindCount は、Bind の本文（ポータル名、文の名前、形式の並び、引数の並び）から、引数の数を読みます。
func bindCount(body []byte) int {
	for range 2 {
		body = body[bytes.IndexByte(body, 0)+1:]
	}
	formats := int(binary.BigEndian.Uint16(body))
	return int(binary.BigEndian.Uint16(body[int16Size+formats*int16Size:]))
}

// readStartup は、接続の最初のメッセージを読みます。文の取り消しの依頼も、そのまま中継できるように返します。
func readStartup(r io.Reader) ([]byte, error) {
	head := make([]byte, startupHeaderSize)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	code := binary.BigEndian.Uint32(head[lengthSize:])
	if code>>protocolMajorBits != protocolMajor && code != cancelRequestCode {
		return nil, errUnsupportedStartup
	}
	return readRest(r, head, int(binary.BigEndian.Uint32(head)))
}

func readMessage(r io.Reader) ([]byte, error) {
	head := make([]byte, messageHeaderSize)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	return readRest(r, head, 1+int(binary.BigEndian.Uint32(head[1:])))
}

// readRest は、head に続く部分を読み、全体で size バイトのメッセージを返します。
func readRest(r io.Reader, head []byte, size int) ([]byte, error) {
	if size < len(head) {
		return nil, errInvalidLength
	}
	message := make([]byte, size)
	copy(message, head)
	_, err := io.ReadFull(r, message[len(head):])
	return message, err
}
