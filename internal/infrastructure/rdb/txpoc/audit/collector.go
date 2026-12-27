package audit

import (
	"context"
	"regexp"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const pingSQL = "-- ping"

var statementNotice = regexp.MustCompile(`(?s)^(?:statement|execute [^:]*): (.*)$`)

// DriverTracer は、収集器が包む tracer です。本番の接続に付けるものと同じ種類の通知を受けます。
type DriverTracer interface {
	pgx.QueryTracer
	pgx.PrepareTracer
	pgx.BatchTracer
	pgx.CopyFromTracer
	pgx.ConnectTracer
	pgxpool.AcquireTracer
}

// Health は、どの区間の操作にも結べなかったものの数です。Setups と Pings 以外が 0 でなければ、記録は使えません。
type Health struct {
	Setups           int
	Pings            int
	Unassigned       int
	UnmatchedNotices int
	UnlistedShapes   int
}

// Collector は、DriverTracer を包み、ctx の区間へ操作を記録します。包んだ tracer には、一覧にある文と、
// 引数を除いた呼び出し、エラーの写しだけを渡します。Batch と COPY は記録せず、そのまま渡します。
type Collector struct {
	DriverTracer

	probe     SpanProbe
	shapes    map[string]bool
	setup     map[string]bool
	observers []string

	mu     sync.Mutex
	conns  map[*pgconn.PgConn]*connection
	health Health
}

// Options は、Collector の構成です。Shapes は記録してよい文、Setup は接続を貸し出す前に流す確認の文です。
type Options struct {
	Probe     SpanProbe
	Shapes    []string
	Setup     []string
	Observers []string
}

type connection struct {
	lent    bool
	current *operation
}

type operationKey struct{}

type prepareKey struct{}

type prepareCall struct{ shape string }

// NewCollector は、inner を包む Collector を作ります。
func NewCollector(inner DriverTracer, opts Options) *Collector {
	c := &Collector{
		DriverTracer: inner, probe: opts.Probe, observers: opts.Observers,
		shapes: map[string]bool{}, setup: map[string]bool{}, conns: map[*pgconn.PgConn]*connection{},
	}
	for _, s := range opts.Shapes {
		c.shapes[s] = true
	}
	for _, s := range opts.Setup {
		c.setup[s] = true
	}
	return c
}

// WithCase は、区間を始め、それを載せた ctx を返します。要求の親の span は、ctx が持つものとします。
func (c *Collector) WithCase(ctx context.Context, caseID, subCaseID string) (context.Context, *Section) {
	sec := &Section{
		caseID: caseID, subCaseID: subCaseID, observers: c.observers, rootSpanID: c.probe.ID(ctx),
		attempt: 1, conns: map[*pgconn.PgConn]int{},
	}
	return context.WithValue(ctx, sectionKey{}, sec), sec
}

// Health は、これまでに操作へ結べなかったものの数を返します。
func (c *Collector) Health() Health {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.health
}

// OnNotice は、サーバーが実行した文の記録を、同じ接続で実行中の操作に結びます。
func (c *Collector) OnNotice(conn *pgconn.PgConn, n *pgconn.Notice) {
	m := statementNotice.FindStringSubmatch(n.Message)
	if m == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cn := c.connectionOf(conn)
	switch {
	case m[1] == pingSQL:
		c.health.Pings++
	case !cn.lent && c.setup[m[1]]:
	case cn.current != nil && cn.current.wire == m[1]:
		op := cn.current
		op.section.mu.Lock()
		defer op.section.mu.Unlock()
		op.section.reach(op, EvidenceStatementLog)
	default:
		c.health.UnmatchedNotices++
	}
}

// TraceAcquireEnd は、貸し出した接続を覚えます。以後の文は、接続の準備とは扱いません。
func (c *Collector) TraceAcquireEnd(ctx context.Context, pool *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	if data.Conn != nil {
		c.mu.Lock()
		c.connectionOf(data.Conn.PgConn()).lent = true
		c.mu.Unlock()
	}
	c.DriverTracer.TraceAcquireEnd(ctx, pool, data)
}

// TraceQueryStart は、呼び出しを記録し、包んだ tracer の開始を呼びます。
func (c *Collector) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	op, shape := c.begin(ctx, conn.PgConn(), data)
	parent := c.probe.ID(ctx)
	ctx = c.DriverTracer.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: shape})
	if op != nil {
		op.section.mu.Lock()
		op.span = c.spanOf(ctx, parent)
		op.section.mu.Unlock()
	}
	return context.WithValue(ctx, operationKey{}, op)
}

// TraceQueryEnd は、結果を記録し、包んだ tracer の終了を、エラーの写しで呼びます。
func (c *Collector) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	c.DriverTracer.TraceQueryEnd(ctx, conn, pgx.TraceQueryEndData{CommandTag: data.CommandTag, Err: RedactError(data.Err)})
	op, _ := ctx.Value(operationKey{}).(*operation)
	if op == nil {
		return
	}
	c.mu.Lock()
	if cn := c.connectionOf(conn.PgConn()); cn.current == op {
		cn.current = nil
	}
	c.mu.Unlock()
	op.section.finish(op, data.CommandTag, data.Err)
}

// TracePrepareStart は、包んだ tracer の開始を、一覧にある文だけで呼びます。
func (c *Collector) TracePrepareStart(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareStartData) context.Context {
	shape := c.shapeOf(data.SQL)
	parent := c.probe.ID(ctx)
	ctx = c.DriverTracer.TracePrepareStart(ctx, conn, pgx.TracePrepareStartData{SQL: shape})
	if op, _ := ctx.Value(operationKey{}).(*operation); op != nil {
		op.section.mu.Lock()
		if span := c.spanOf(ctx, parent); span != nil {
			op.prepares = append(op.prepares, span)
		}
		op.section.mu.Unlock()
	}
	return context.WithValue(ctx, prepareKey{}, prepareCall{shape: shape})
}

// TracePrepareEnd は、準備の結果を、外側の操作に結んで記録します。すでに準備済みだった呼び出しは記録しません。
func (c *Collector) TracePrepareEnd(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareEndData) {
	c.DriverTracer.TracePrepareEnd(ctx, conn, pgx.TracePrepareEndData{
		AlreadyPrepared: data.AlreadyPrepared, Err: RedactError(data.Err),
	})
	op, _ := ctx.Value(operationKey{}).(*operation)
	call, ok := ctx.Value(prepareKey{}).(prepareCall)
	if op == nil || !ok || data.AlreadyPrepared {
		return
	}
	op.section.finishPrepare(op, call.shape, data.Err)
}

func (c *Collector) begin(ctx context.Context, conn *pgconn.PgConn, data pgx.TraceQueryStartData) (*operation, string) {
	c.mu.Lock()
	cn := c.connectionOf(conn)
	if !cn.lent && c.setup[data.SQL] {
		c.health.Setups++
		c.mu.Unlock()
		return nil, data.SQL
	}
	c.mu.Unlock()

	shape := c.shapeOf(data.SQL)
	sec := sectionOf(ctx)
	if sec == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.health.Unassigned++
		return nil, shape
	}
	op := sec.start(conn, data.SQL, shape, bindCount(data.Args))
	c.mu.Lock()
	defer c.mu.Unlock()
	cn.current = op
	return op, shape
}

func (c *Collector) shapeOf(sql string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shapes[sql] || c.setup[sql] {
		return sql
	}
	c.health.UnlistedShapes++
	return unlistedShape
}

func (c *Collector) connectionOf(conn *pgconn.PgConn) *connection {
	cn, ok := c.conns[conn]
	if !ok {
		cn = &connection{}
		c.conns[conn] = cn
	}
	return cn
}

func (c *Collector) spanOf(ctx context.Context, parent string) *tracedSpan {
	id := c.probe.ID(ctx)
	if id == parent || !c.probe.Recording(ctx) {
		return nil
	}
	return &tracedSpan{id: id, parent: parent, recording: func() bool { return c.probe.Recording(ctx) }}
}

func bindCount(args []any) int {
	n := 0
	for _, a := range args {
		switch a.(type) {
		case pgx.QueryExecMode, pgx.QueryResultFormats, pgx.QueryResultFormatsByOID:
		default:
			n++
		}
	}
	return n
}
