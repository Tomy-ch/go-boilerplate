// Package pgrelay は、テストの接続と PostgreSQL の間に入り、選んだ文を止めるか、接続ごと切る中継です。
//
// COMMIT の応答だけが届かない、のような、サーバーの側からは作れない失敗を作るために使います。driver の内部のテストからも
// 使えるよう、driver を import しません。
package pgrelay

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// 中継が見分ける文の種類の値です。CommandExecute は拡張問合せの Execute を表します。
const (
	CommandOther Command = iota
	CommandBegin
	CommandCommit
	CommandRollback
	CommandSavepoint
	CommandExecute
)

// 中継の扱いの値です。HoldResponse は文を転送して応答を、HoldRequest は文そのものを Release まで保留し、
// Drop は文を転送せずに両方の接続を切ります。
const (
	ActionForward Action = iota
	ActionHoldResponse
	ActionHoldRequest
	ActionDrop
)

const (
	cancelRequestCode = 80877102
	sslRequestCode    = 80877103
	gssEncRequestCode = 80877104
	maxStartupLength  = 10000
	startupHeaderLen  = 8
	messageHeaderLen  = 5
	relayBufferSize   = 32 * 1024
	clientFrameBuffer = 64
)

var errStartupTooLong = xerrors.New("startup message too long")

// Command は、中継が見分ける文の種類です。
type Command int

// Action は、中継が指示を受けた文をどう扱うかです。
type Action int

// Directive は、次に現れた 1 つの文への指示です。Reached は文が届いたとき、Held はサーバーの応答を受け取って
// 保留したとき、Delivered は保留した応答を渡し終えたときに閉じられます。nil のチャネルは閉じません。
type Directive struct {
	Action    Action
	Reached   chan struct{}
	Held      chan struct{}
	Release   chan struct{}
	Delivered chan struct{}
}

// RelayEvent は、中継を通った 1 つの文の記録です。
type RelayEvent struct {
	Conn    int
	Command Command
	SQL     string
	At      time.Time
}

// RelayCounts は、中継を通った文の種類ごとの数と、CancelRequest の接続の数です。
type RelayCounts struct {
	Begin          int
	Commit         int
	Rollback       int
	Savepoint      int
	Other          int
	Execute        int
	CancelRequests int
}

// Relay は、PostgreSQL のワイヤプロトコルを中継し、tx 制御の文を数え、指示に従って保留・破棄する TCP 中継です。
// SSL での接続は扱いません。
type Relay struct {
	upstream string
	ln       net.Listener

	mu             sync.Mutex
	directives     map[Command][]*Directive
	events         []RelayEvent
	cancelRequests int
	forwardCancel  bool
	nextConn       int
	conns          map[net.Conn]struct{}
	closed         bool
	done           chan struct{}

	wg sync.WaitGroup
}

type clientFrame struct {
	typ byte
	msg []byte
}

type pump struct {
	relay  *Relay
	connID int
	client net.Conn
	server net.Conn
	hold   chan *Directive
	batch  []byte
}

// StartRelay は、ループバックの空きポートで待ち受け、upstream へ中継する Relay を起動します。
func StartRelay(ctx context.Context, upstream string) (*Relay, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to listen for relay")
	}
	r := &Relay{
		upstream:      upstream,
		ln:            ln,
		directives:    map[Command][]*Directive{},
		forwardCancel: true,
		conns:         map[net.Conn]struct{}{},
		done:          make(chan struct{}),
	}
	r.wg.Add(1)
	go r.acceptLoop()
	return r, nil
}

// Addr は、待ち受けているアドレスです。
func (r *Relay) Addr() string { return r.ln.Addr().String() }

// Expect は、種類 cmd の次の文への指示を登録します。同じ種類の指示は登録順に 1 回ずつ使われます。
func (r *Relay) Expect(cmd Command, d *Directive) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.directives[cmd] = append(r.directives[cmd], d)
}

// SetForwardCancelRequests は、CancelRequest の接続を上流へ転送するかを切り替えます。既定は転送します。
func (r *Relay) SetForwardCancelRequests(forward bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forwardCancel = forward
}

// Events は、記録した文の写しを返します。
func (r *Relay) Events() []RelayEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]RelayEvent(nil), r.events...)
}

// Counts は、これまでの数を返します。
func (r *Relay) Counts() RelayCounts {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := RelayCounts{CancelRequests: r.cancelRequests}
	for _, e := range r.events {
		switch e.Command {
		case CommandBegin:
			c.Begin++
		case CommandCommit:
			c.Commit++
		case CommandRollback:
			c.Rollback++
		case CommandSavepoint:
			c.Savepoint++
		case CommandExecute:
			c.Execute++
		case CommandOther:
			c.Other++
		}
	}
	return c
}

// Close は、待ち受けと中継中の接続をすべて閉じ、中継の処理が終わるまで待ちます。止めている文と応答は、Release を待たずに捨てます。
func (r *Relay) Close() error {
	err := r.ln.Close()
	r.mu.Lock()
	if !r.closed {
		close(r.done)
	}
	r.closed = true
	for c := range r.conns {
		_ = c.Close()
	}
	r.mu.Unlock()
	r.wg.Wait()
	return err
}

// track は、Close で閉じる接続に c を加えます。Close の後なら、その場で閉じます。
func (r *Relay) track(c net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		_ = c.Close()
		return
	}
	r.conns[c] = struct{}{}
}

func (r *Relay) acceptLoop() {
	defer r.wg.Done()
	for {
		client, err := r.ln.Accept()
		if err != nil {
			return
		}
		r.track(client)
		r.wg.Go(func() {
			r.serve(client)
		})
	}
}

func (r *Relay) dialUpstream() (net.Conn, error) {
	var d net.Dialer
	c, err := d.Dial("tcp", r.upstream)
	if err != nil {
		return nil, err
	}
	r.track(c)
	return c, nil
}

func (r *Relay) serve(client net.Conn) {
	defer func() { _ = client.Close() }()

	startup, code, err := readStartup(client)
	for err == nil && (code == sslRequestCode || code == gssEncRequestCode) {
		if _, err = client.Write([]byte{'N'}); err != nil {
			return
		}
		startup, code, err = readStartup(client)
	}
	if err != nil {
		return
	}

	if code == cancelRequestCode {
		r.forwardCancelRequest(startup)
		return
	}

	server, err := r.dialUpstream()
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	if _, err := server.Write(startup); err != nil {
		return
	}

	r.mu.Lock()
	r.nextConn++
	connID := r.nextConn
	r.mu.Unlock()

	p := &pump{relay: r, connID: connID, client: client, server: server, hold: make(chan *Directive, 1)}
	done := make(chan struct{})
	go func() {
		p.serverToClient()
		if c, ok := client.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		}
		close(done)
	}()
	p.clientToServer()
	_ = server.Close()
	_ = client.Close()
	<-done
}

func (r *Relay) forwardCancelRequest(msg []byte) {
	r.mu.Lock()
	r.cancelRequests++
	forward := r.forwardCancel
	r.mu.Unlock()
	if !forward {
		return
	}
	server, err := r.dialUpstream()
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	_, _ = server.Write(msg)
	_, _ = io.Copy(io.Discard, server)
}

func (r *Relay) record(connID int, cmd Command, sql string) *Directive {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, RelayEvent{Conn: connID, Command: cmd, SQL: sql, At: time.Now()})
	queue := r.directives[cmd]
	if len(queue) == 0 {
		return nil
	}
	r.directives[cmd] = queue[1:]
	return queue[0]
}

func (p *pump) clientToServer() {
	frames := make(chan clientFrame, clientFrameBuffer)
	gone := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(gone)
		for {
			typ, msg, err := readMessage(p.client)
			if err != nil {
				return
			}
			select {
			case frames <- clientFrame{typ: typ, msg: msg}:
			case <-stop:
				return
			}
		}
	}()
	for {
		f, ok := nextFrame(frames, gone)
		if !ok {
			p.flush()
			return
		}
		if !p.forward(f, gone) {
			return
		}
	}
}

func nextFrame(frames <-chan clientFrame, gone <-chan struct{}) (clientFrame, bool) {
	select {
	case f := <-frames:
		return f, true
	case <-gone:
	}
	select {
	case f := <-frames:
		return f, true
	default:
		return clientFrame{}, false
	}
}

func (p *pump) forward(f clientFrame, gone <-chan struct{}) bool {
	cmd, sql, track := classifyMessage(f.typ, f.msg)
	var d *Directive
	if track {
		d = p.relay.record(p.connID, cmd, sql)
	}
	if d != nil {
		signal(d.Reached)
		if !p.flush() {
			return false
		}
		switch d.Action {
		case ActionDrop:
			return false
		case ActionHoldRequest:
			select {
			case <-d.Release:
			case <-gone:
				return false
			case <-p.relay.done:
				return false
			}
		case ActionHoldResponse:
			select {
			case p.hold <- d:
			case <-p.relay.done:
				return false
			}
		case ActionForward:
		}
	}
	p.batch = append(p.batch, f.msg...)
	if d == nil && continuesBatch(f.typ) {
		return true
	}
	return p.flush()
}

// flush は、溜めたメッセージを 1 回で書きます。
// Execute と Sync を分けて書くと、サーバーが Sync を読む前に接続を終わらせたとき、接続がリセットされ、
// 送り切れていない行とエラーの応答が失われます。
func (p *pump) flush() bool {
	if len(p.batch) == 0 {
		return true
	}
	_, err := p.server.Write(p.batch)
	p.batch = nil
	return err == nil
}

// continuesBatch は、typ が、後に Sync か Flush が続く拡張問合せのメッセージかを返します。
func continuesBatch(typ byte) bool {
	switch typ {
	case 'P', 'B', 'D', 'E', 'C':
		return true
	default:
		return false
	}
}

func (p *pump) serverToClient() {
	buf := make([]byte, relayBufferSize)
	for {
		n, err := p.server.Read(buf)
		if n > 0 {
			var d *Directive
			select {
			case d = <-p.hold:
				signal(d.Held)
				select {
				case <-d.Release:
				case <-p.relay.done:
					return
				}
			default:
			}
			if _, werr := p.client.Write(buf[:n]); werr != nil {
				return
			}
			if d != nil {
				signal(d.Delivered)
			}
		}
		if err != nil {
			return
		}
	}
}

func signal(ch chan struct{}) {
	if ch != nil {
		close(ch)
	}
}

func readStartup(c net.Conn) ([]byte, uint32, error) {
	head := make([]byte, startupHeaderLen)
	if _, err := io.ReadFull(c, head); err != nil {
		return nil, 0, err
	}
	length := binary.BigEndian.Uint32(head[:4])
	if length < startupHeaderLen || length > maxStartupLength {
		return nil, 0, errStartupTooLong
	}
	msg := make([]byte, length)
	copy(msg, head)
	if _, err := io.ReadFull(c, msg[startupHeaderLen:]); err != nil {
		return nil, 0, err
	}
	return msg, binary.BigEndian.Uint32(head[4:8]), nil
}

func readMessage(c net.Conn) (byte, []byte, error) {
	head := make([]byte, messageHeaderLen)
	if _, err := io.ReadFull(c, head); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(head[1:5])
	msg := make([]byte, 1+int(length))
	copy(msg, head)
	if _, err := io.ReadFull(c, msg[messageHeaderLen:]); err != nil {
		return 0, nil, err
	}
	return head[0], msg, nil
}

func classifyMessage(typ byte, msg []byte) (Command, string, bool) {
	switch typ {
	case 'Q':
		sql := cString(msg[5:])
		return classifySQL(sql), sql, true
	case 'P':
		body := msg[5:]
		name := cString(body)
		sql := cString(body[min(len(name)+1, len(body)):])
		return classifySQL(sql), sql, classifySQL(sql) != CommandOther
	case 'E':
		return CommandExecute, "", true
	default:
		return CommandOther, "", false
	}
}

func classifySQL(sql string) Command {
	s := strings.ToLower(strings.TrimSpace(sql))
	switch {
	case strings.HasPrefix(s, "begin"), strings.HasPrefix(s, "start transaction"):
		return CommandBegin
	case strings.HasPrefix(s, "commit"), s == "end":
		return CommandCommit
	case strings.HasPrefix(s, "rollback to"):
		return CommandSavepoint
	case strings.HasPrefix(s, "rollback"), s == "abort":
		return CommandRollback
	case strings.HasPrefix(s, "savepoint"), strings.HasPrefix(s, "release"):
		return CommandSavepoint
	default:
		return CommandOther
	}
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
