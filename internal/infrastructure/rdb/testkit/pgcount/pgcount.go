// Package pgcount は、試験の接続と PostgreSQL の間に入り、往復の数と、文ごとの引数の数を数えます。
package pgcount

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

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

	maxMessageSize = 64 << 20
	dialTimeout    = 10 * time.Second
)

var (
	errUnsupportedStartup = xerrors.New("the counter relays neither TLS nor GSS connections")
	errUnsyncedQuery      = xerrors.New("the counter cannot match a simple query sent before the pending sync")
	errInvalidLength      = xerrors.New("the message length is out of range")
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
	// RoundTrips は、応答の終わりが届いた区切りの数です。文の準備と、BEGIN・COMMIT・ROLLBACK も数えます。
	// pgxpool が、使っていなかった接続を貸し出す前に送る確認は数えません。
	RoundTrips int
	// Binds は、引数を結んだ文ごとの引数の数で、送った順に並びます。引数の無い文は 0 です。
	Binds []int
}

// exchange は、1 本の接続のやり取りです。
type exchange struct {
	counter *Counter
	// pending は、応答の終わりを待つ区切りを送った順に持ちます。値は、往復に数えるかどうかです。
	pending []bool
	// unsynced は、拡張問い合わせのメッセージの後に、まだ Sync を送っていないことを表します。
	unsynced bool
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

// accept は、待ち受けが閉じるまで接続を中継します。閉じると、PostgreSQL への接続の途中でも取り消します。
func (c *Counter) accept() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for {
		client, err := c.listener.Accept()
		if err != nil {
			return
		}
		c.wg.Go(func() { c.relay(ctx, client) })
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
func (c *Counter) relay(ctx context.Context, client net.Conn) {
	defer func() { _ = client.Close() }()
	c.track(client)

	startup, err := readStartup(client)
	if err != nil {
		return
	}
	server, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", c.upstream)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	c.track(server)

	e := &exchange{counter: c}
	c.wg.Go(func() {
		forward(server, client, e.received)
		_ = client.Close()
	})
	if _, err := server.Write(startup); err != nil {
		return
	}
	forward(client, server, e.sent)
}

// sent は、クライアントが送ったメッセージの、引数の数と区切りを記録します。
// Sync の前に送られた単純な問い合わせは、エラーのときに応答が返らず、区切りと対応しなくなるので、断ります。
func (e *exchange) sent(message []byte) error {
	e.counter.mu.Lock()
	defer e.counter.mu.Unlock()
	body := message[messageHeaderSize:]
	switch message[0] {
	case 'S':
		e.unsynced = false
		e.pending = append(e.pending, true)
	case 'P', 'D', 'E', 'C':
		e.unsynced = true
	case 'Q':
		if e.unsynced {
			return errUnsyncedQuery
		}
		e.pending = append(e.pending, string(body) != poolPing)
	case 'B':
		e.unsynced = true
		n, err := bindCount(body)
		if err != nil {
			return err
		}
		e.counter.counts.Binds = append(e.counter.counts.Binds, n)
	}
	return nil
}

// received は、応答の終わり（ReadyForQuery）が届いた区切りを、往復に数えます。
func (e *exchange) received(message []byte) error {
	e.counter.mu.Lock()
	defer e.counter.mu.Unlock()
	if message[0] != 'Z' || len(e.pending) == 0 {
		return nil
	}
	if e.pending[0] {
		e.counter.counts.RoundTrips++
	}
	e.pending = e.pending[1:]
	return nil
}

// forward は、from のメッセージを、observe に渡してから to へ送ります。
// 送る前に渡すので、結果を受け取った側は、その文を含む数を読めます。
func forward(from io.Reader, to io.Writer, observe func(message []byte) error) {
	for {
		message, err := readMessage(from)
		if err != nil {
			return
		}
		if err := observe(message); err != nil {
			return
		}
		if _, err := to.Write(message); err != nil {
			return
		}
	}
}

// bindCount は、Bind の本文（ポータル名、文の名前、形式の並び、引数の並び）から、引数の数を読みます。
func bindCount(body []byte) (int, error) {
	r := bufio.NewReader(bytes.NewReader(body))
	for range 2 {
		if _, err := r.ReadBytes(0); err != nil {
			return 0, err
		}
	}
	var formats, params uint16
	if err := binary.Read(r, binary.BigEndian, &formats); err != nil {
		return 0, err
	}
	if _, err := r.Discard(int(formats) * int16Size); err != nil {
		return 0, err
	}
	if err := binary.Read(r, binary.BigEndian, &params); err != nil {
		return 0, err
	}
	return int(params), nil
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
	if size < len(head) || size > maxMessageSize {
		return nil, errInvalidLength
	}
	message := make([]byte, size)
	copy(message, head)
	_, err := io.ReadFull(r, message[len(head):])
	return message, err
}
