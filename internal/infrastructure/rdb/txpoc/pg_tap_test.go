package txpoc

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/xerrors"
)

const (
	tapKindSent         = "sent"
	tapKindResult       = "result"
	tapKindBegin        = "txBegin"
	tapKindCommit       = "txCommit"
	tapKindRollback     = "txRollback"
	tapKindCopyAccepted = "copyAccepted"
	tapKindCopyData     = "copyData"
	tapKindCopyDone     = "copyDone"

	tapInt16Size    = 2
	tapClientBuffer = 1024

	// pgxpool が、しばらく使っていない接続を貸し出す前に送る文です。
	poolPing       = "-- ping"
	tapDialTimeout = 5 * time.Second

	tapSettleLimit = time.Second
	tapSettlePoll  = time.Millisecond
)

var (
	errCopyHeld = xerrors.New("a COPY is already waiting to be held")
	dollarQuote = regexp.MustCompile(`\$(?:\D|$)`)
	sqlLiteral  = regexp.MustCompile(`'(?:[^']|'')*'|\$\d+|\b\d[\w.]*`)
)

// PGTap は、測定用の接続と DB の間に入り、双方向の通信から文・結果・tx の出来事を数えます。
// 1 回の単純問い合わせに複数の文を入れたものは、1 つの文と数えます。
// 返事を待たずに次の文を送る使い方（pgx の Pipeline と Batch）には使えません。
// database/sql は文をこの形で送らず、無効になった準備済みの文を閉じるときだけ使うので、往復が 1 回増えます。
type PGTap struct {
	upstream string
	ln       net.Listener
	wg       sync.WaitGroup

	mu         sync.Mutex
	conns      map[net.Conn]struct{}
	events     []pgverify.Event
	roundTrips int
	connSeq    int
	txSeq      int
	opSeq      int
	forwarding int
	copyEnds   int
	gate       *PGCopyGate
	closed     bool
	stopped    chan struct{}
}

// PGCopyGate は、最初の COPY データを DB へ送った所で通信を止め、Forwarded を閉じます。Release を閉じると続きます。
// DB が COPY を断ったときは止めず、Forwarded も閉じません。
type PGCopyGate struct {
	Forwarded chan struct{}
	Release   chan struct{}
}

// PGTapMark は、Since で数え始める位置です。
type PGTapMark struct {
	events     int
	roundTrips int
	copyEnds   int
}

// PGWindow は、ある位置からの出来事と、往復の数です。Unsettled は、COPY のデータを送れたかが決まらないうちに数えたことを表します。
// CopyEnds は、クライアントの「COPY のデータはこれで終わり」の知らせを、DB へ送ろうとした数です。
type PGWindow struct {
	Unsettled  bool
	Events     []pgverify.Event
	RoundTrips int
	CopyEnds   int
}

type tapOp struct {
	seq    int
	sql    string
	binds  int
	simple bool
	batch  int
}

type tapMessage struct {
	typ byte
	raw []byte
}

type tapConn struct {
	tap       *PGTap
	seq       int
	tx        int
	client    net.Conn
	server    net.Conn
	copyReply chan bool
	gone      chan struct{}
	left      chan struct{}

	statements map[string]string
	portals    map[string]tapOp
	parsing    []tapOp
	sent       int
	answered   int
	pending    []tapOp
	rows       int64

	copyAccepted  bool
	copyForwarded bool
	copyReported  bool

	// forwarding は、COPY のデータを DB へ送っている途中かを、readyWaiting は、その間に応答の終わりが届いたかを表します。
	forwarding   bool
	readyWaiting bool
}

// StartPGTap は、upstream へつなぐ PGTap を始めます。
func StartPGTap(ctx context.Context, upstream string) (*PGTap, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &PGTap{upstream: upstream, ln: ln, conns: map[net.Conn]struct{}{}, stopped: make(chan struct{})}
	p.wg.Go(func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			p.track(client)
			p.wg.Go(func() { p.serve(client) })
		}
	})
	return p, nil
}

// Addr は、測定用の接続がつなぐ先です。
func (p *PGTap) Addr() string { return p.ln.Addr().String() }

// Close は、すべての接続を切り、終わるまで待ちます。
func (p *PGTap) Close() error {
	err := p.ln.Close()
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.stopped)
	}
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
	return err
}

// Conns は、開いている接続の数です。クライアント側と DB 側を別に数えます。
func (p *PGTap) Conns() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.conns)
}

// HoldCopy は、どの接続のものでも、次の COPY を 1 回だけ止めます。接続を 1 本に絞った環境で使います。
// 前に頼んだ分がまだ使われていなければ失敗します。止めている間に切断に気づけるのは、溜まった送信が
// tapClientBuffer 通までの COPY です。
func (p *PGTap) HoldCopy() (*PGCopyGate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gate != nil {
		return nil, errCopyHeld
	}
	p.gate = &PGCopyGate{Forwarded: make(chan struct{}), Release: make(chan struct{})}
	return p.gate, nil
}

// Mark は、いまの位置を返します。
func (p *PGTap) Mark() PGTapMark {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PGTapMark{events: len(p.events), roundTrips: p.roundTrips, copyEnds: p.copyEnds}
}

// Since は、m より後の出来事を、すべての番号を現れた順に 1 から振り直して返します。
// 送っている途中の COPY のデータがあれば、送れたかが決まるまで、tapSettleLimit を上限に待ちます。
func (p *PGTap) Since(m PGTapMark) PGWindow {
	for deadline := time.Now().Add(tapSettleLimit); p.isForwarding() && time.Now().Before(deadline); {
		time.Sleep(tapSettlePoll)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	events := append([]pgverify.Event(nil), p.events[m.events:]...)
	ops, txs, conns := map[int]int{}, map[int]int{0: 0}, map[int]int{}
	for i := range events {
		e := &events[i]
		e.EventSeq = i + 1
		e.OpSeq = renumber(ops, e.OpSeq, len(ops)+1)
		e.TxSeq = renumber(txs, e.TxSeq, len(txs))
		e.ConnSeq = renumber(conns, e.ConnSeq, len(conns)+1)
	}
	return PGWindow{
		Unsettled: p.forwarding > 0, Events: events,
		RoundTrips: p.roundTrips - m.roundTrips, CopyEnds: p.copyEnds - m.copyEnds,
	}
}

func (p *PGTap) isForwarding() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.forwarding > 0
}

func renumber(seen map[int]int, seq, next int) int {
	if n, ok := seen[seq]; ok {
		return n
	}
	seen[seq] = next
	return next
}

// Binds は、送った文ごとの bind の数です。
func (w PGWindow) Binds() []int {
	binds := []int{}
	for _, e := range w.Events {
		if e.Kind == tapKindSent && e.BindCount != nil {
			binds = append(binds, *e.BindCount)
		}
	}
	return binds
}

// Statements は、実行を頼んだ文の数です。tx の開始と終了、準備で断られた文は含みません。
func (w PGWindow) Statements() int {
	return len(w.Binds())
}

func (p *PGTap) track(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = c.Close()
	}
	p.conns[c] = struct{}{}
}

func (p *PGTap) drop(c net.Conn) {
	_ = c.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.conns, c)
}

func (p *PGTap) dial() (net.Conn, error) {
	d := net.Dialer{Timeout: tapDialTimeout}
	c, err := d.Dial("tcp", p.upstream)
	if err != nil {
		return nil, err
	}
	p.track(c)
	return c, nil
}

func (p *PGTap) serve(client net.Conn) {
	defer p.drop(client)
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
	server, err := p.dial()
	if err != nil {
		return
	}
	defer p.drop(server)
	if _, err := server.Write(startup); err != nil {
		return
	}
	if code == cancelRequestCode {
		_, _ = io.Copy(io.Discard, server)
		return
	}

	p.mu.Lock()
	p.connSeq++
	c := &tapConn{
		tap: p, seq: p.connSeq, client: client, server: server,
		copyReply: make(chan bool, 1), gone: make(chan struct{}), left: make(chan struct{}),
		statements: map[string]string{}, portals: map[string]tapOp{}, answered: -1,
	}
	p.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.serverToClient()
	}()
	messages := make(chan tapMessage, tapClientBuffer)
	reading := make(chan struct{})
	go func() {
		defer close(reading)
		c.readClient(messages)
	}()
	c.clientToServer(messages)
	_ = server.Close()
	<-done
	<-reading
}

// readClient は、クライアントの送信を messages へ渡し続けます。COPY を止めている間も、切断と終了の通知を left で知らせるためです。
func (c *tapConn) readClient(messages chan<- tapMessage) {
	defer close(messages)
	defer close(c.left)
	for {
		typ, msg, err := readMessage(c.client)
		if err != nil {
			return
		}
		select {
		case messages <- tapMessage{typ: typ, raw: msg}:
			if typ == 'X' {
				return
			}
		case <-c.gone:
			return
		case <-c.tap.stopped:
			return
		}
	}
}

func (c *tapConn) clientToServer(messages <-chan tapMessage) {
	var held *PGCopyGate
	for m := range messages {
		if held != nil && !c.wait(held.Release) {
			return
		}
		if m.typ == 'Q' {
			c.discardCopyReply()
		}
		gate, alive := c.gateFor(m.typ)
		if !alive {
			return
		}
		c.observeClient(m.typ, m.raw[messageHeaderLen:])
		if err := c.forward(m); err != nil {
			return
		}
		if gate != nil {
			close(gate.Forwarded)
		}
		held = gate
	}
}

// forward は、m を DB へ送ります。COPY のデータを送っている間に届いた応答の終わりは、転送を残してから処理します。
// 先に処理すると、どの文の転送だったかが失われます。
func (c *tapConn) forward(m tapMessage) error {
	if m.typ == 'c' {
		c.tap.countCopyEnd()
	}
	if m.typ != 'd' {
		_, err := c.server.Write(m.raw)
		return err
	}
	c.setForwarding()
	_, err := c.server.Write(m.raw)
	c.settleForwarding(err == nil)
	return err
}

func (p *PGTap) countCopyEnd() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.copyEnds++
}

func (c *tapConn) setForwarding() {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	c.forwarding = true
	c.tap.forwarding++
}

// settleForwarding は、送れたデータを転送として残し、待たせていた応答の終わりを処理します。
func (c *tapConn) settleForwarding(sent bool) {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	c.forwarding = false
	c.tap.forwarding--
	if sent {
		c.copyForwarded = true
		c.reportCopyData()
	}
	if c.readyWaiting {
		c.readyWaiting = false
		c.ready()
	}
}

func (c *tapConn) discardCopyReply() {
	select {
	case <-c.copyReply:
	default:
	}
}

// gateFor は、typ が COPY のデータで、止める頼みがあり、DB が COPY を受け入れたときだけ、その頼みを返します。
// 2 つ目の戻り値は、待つ間に接続が終わると false です。
func (c *tapConn) gateFor(typ byte) (*PGCopyGate, bool) {
	if typ != 'd' {
		return nil, true
	}
	gate := c.takeGate()
	if gate == nil {
		return nil, true
	}
	accepted, alive := c.waitCopyReply()
	if !accepted {
		return nil, alive
	}
	return gate, alive
}

func (c *tapConn) wait(ch <-chan struct{}) bool {
	select {
	case <-ch:
		select {
		case <-c.left:
			return false
		default:
			return true
		}
	case <-c.left:
		return false
	case <-c.gone:
		return false
	case <-c.tap.stopped:
		return false
	}
}

func (c *tapConn) waitCopyReply() (bool, bool) {
	select {
	case accepted := <-c.copyReply:
		return accepted, true
	case <-c.left:
		return false, false
	case <-c.gone:
		return false, false
	case <-c.tap.stopped:
		return false, false
	}
}

func (c *tapConn) takeGate() *PGCopyGate {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	gate := c.tap.gate
	c.tap.gate = nil
	return gate
}

func (c *tapConn) serverToClient() {
	defer close(c.gone)
	defer func() { _ = c.client.Close() }()
	for {
		typ, msg, err := readMessage(c.server)
		if err != nil {
			return
		}
		c.observeServer(typ, msg[messageHeaderLen:])
		if typ == 'G' || typ == 'Z' {
			select {
			case c.copyReply <- typ == 'G':
			default:
			}
		}
		if _, err := c.client.Write(msg); err != nil {
			return
		}
	}
}

func (c *tapConn) observeClient(typ byte, body []byte) {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	switch typ {
	case 'P':
		name := cString(body)
		sql := cString(body[len(name)+1:])
		c.statements[name] = sql
		c.parsing = append(c.parsing, tapOp{sql: sql, batch: c.sent})
	case 'B':
		portal := cString(body)
		body = body[len(portal)+1:]
		name := cString(body)
		c.portals[portal] = tapOp{sql: c.statements[name], binds: bindCount(body[len(name)+1:])}
	case 'E':
		c.start(c.portals[cString(body)])
	case 'Q':
		c.copyForwarded = false
		c.start(tapOp{sql: cString(body), simple: true})
		c.sent++
	case 'S':
		c.sent++
	}
}

func (c *tapConn) observeServer(typ byte, body []byte) {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	switch typ {
	case 'T', 'n':
		if len(c.parsing) > 0 {
			c.parsing = c.parsing[1:]
		}
	case 'D':
		c.rows++
	case 'G':
		c.emit(tapKindCopyAccepted, c.head(), nil)
		c.copyAccepted = true
		c.reportCopyData()
	case 'C':
		c.finish(cString(body))
	case 'E':
		if len(c.pending) == 0 && len(c.parsing) > 0 {
			c.reject(c.parsing[0])
		}
		if len(c.pending) > 0 {
			c.emit(tapKindResult, c.head(), func(e *pgverify.Event) { e.SQLState = errorCode(body) })
		}
	case 'Z':
		if c.forwarding {
			c.readyWaiting = true
			return
		}
		c.ready()
	}
}

// ready は、応答の終わりで、答えの済んだ文を片付けます。
func (c *tapConn) ready() {
	if !slices.ContainsFunc(c.pending, func(op tapOp) bool { return op.batch <= c.answered && op.sql == poolPing }) {
		c.tap.roundTrips++
	}
	c.pending = c.unanswered(c.pending)
	c.parsing = c.unanswered(c.parsing)
	c.answered++
	c.rows = 0
	c.copyAccepted, c.copyForwarded, c.copyReported = false, false, false
}

func (c *tapConn) start(op tapOp) {
	c.tap.opSeq++
	op.seq, op.batch = c.tap.opSeq, c.sent
	c.pending = append(c.pending, op)
	if op.sql == poolPing {
		return
	}
	switch classifySQL(op.sql) {
	case pgrelay.CommandBegin, pgrelay.CommandCommit, pgrelay.CommandRollback:
		if !strings.Contains(strings.TrimRight(op.sql, "; \t\r\n"), ";") {
			return
		}
	case pgrelay.CommandOther, pgrelay.CommandSavepoint, pgrelay.CommandExecute:
	}
	c.emit(tapKindSent, op, func(e *pgverify.Event) { e.BindCount = &op.binds })
}

// reportCopyData は、DB が COPY を受け入れ、データの転送も始まったときに、1 回だけ出来事にします。
// pgx は受け入れの返事を待たずにデータを送るので、断られた COPY でもデータは届きます。
func (c *tapConn) reportCopyData() {
	if c.copyAccepted && c.copyForwarded && !c.copyReported {
		c.copyReported = true
		c.emit(tapKindCopyData, c.head(), nil)
	}
}

// reject は、準備で断られて実行に進まなかった文を、bind の数を持たない送信として残します。
func (c *tapConn) reject(op tapOp) {
	c.tap.opSeq++
	op.seq = c.tap.opSeq
	c.pending = append(c.pending, op)
	c.emit(tapKindSent, op, nil)
}

func (c *tapConn) unanswered(ops []tapOp) []tapOp {
	return slices.DeleteFunc(ops, func(op tapOp) bool { return op.batch <= c.answered })
}

func (c *tapConn) finish(tag string) {
	op := c.head()
	fields := strings.Fields(tag)
	verb := ""
	if len(fields) > 0 {
		verb = fields[0]
	}
	switch {
	case classifySQL(op.sql) == pgrelay.CommandSavepoint:
		c.emit(tapKindResult, op, nil)
	case verb == "BEGIN":
		c.tap.txSeq++
		c.tx = c.tap.txSeq
		c.emit(tapKindBegin, op, nil)
	case verb == "COMMIT":
		c.emit(tapKindCommit, op, nil)
		c.tx = 0
	case verb == "ROLLBACK":
		c.emit(tapKindRollback, op, nil)
		c.tx = 0
	case verb == "COPY":
		c.emit(tapKindCopyDone, op, func(e *pgverify.Event) { e.RowsAffected = affectedRows(fields) })
	default:
		rows := c.rows
		c.emit(tapKindResult, op, func(e *pgverify.Event) {
			e.RowsReturned = &rows
			if verb != "SELECT" {
				e.RowsAffected = affectedRows(fields)
			}
		})
	}
	c.rows = 0
	if !op.simple && len(c.pending) > 0 {
		c.pending = c.pending[1:]
	}
}

func (c *tapConn) head() tapOp {
	if len(c.pending) == 0 {
		return tapOp{}
	}
	return c.pending[0]
}

func (c *tapConn) emit(kind string, op tapOp, edit func(*pgverify.Event)) {
	e := pgverify.Event{Attempt: 1, TxSeq: c.tx, ConnSeq: c.seq, OpSeq: op.seq, Kind: kind, SQLShape: sqlShape(op.sql)}
	if edit != nil {
		edit(&e)
	}
	c.tap.events = append(c.tap.events, e)
}

// sqlShape は、sql の文字列と数の値を ? に替えます。$1 のような bind の番号は残します。
// ドル引用や逆斜線を含む文は、値の終わりを決められないので、全体を ? にします。
func sqlShape(sql string) string {
	if strings.Contains(sql, `\`) || dollarQuote.MatchString(sql) {
		return "?"
	}
	return sqlLiteral.ReplaceAllStringFunc(sql, func(m string) string {
		if m[0] == '$' {
			return m
		}
		return "?"
	})
}

func bindCount(body []byte) int {
	formats := int(binary.BigEndian.Uint16(body))
	return int(binary.BigEndian.Uint16(body[tapInt16Size+formats*tapInt16Size:]))
}

func affectedRows(tag []string) *int64 {
	n, err := strconv.ParseInt(tag[len(tag)-1], 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func errorCode(body []byte) string {
	for len(body) > 1 {
		value := cString(body[1:])
		if body[0] == 'C' {
			return value
		}
		body = body[len(value)+2:]
	}
	return ""
}
