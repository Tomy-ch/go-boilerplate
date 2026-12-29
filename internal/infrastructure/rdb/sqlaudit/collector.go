package sqlaudit

import (
	"context"
	"regexp"
	"strings"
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

// Health は、接続の確認（Setups・SetupNotices・Pings）と、記録の異常の件数です。Unassigned・UnmatchedNotices・UnlistedShapes・
// BatchMismatch のどれかが 0 でなければ、記録は使えません。BatchMismatch は、Batch の結果の通知が次の文のものでなかった数です。PrepareMismatch は、準備が「引数のある文をその接続で初めて使うときだけ 1 回」に合わなかった数です。
// Batch と COPY が裏で行う準備は届かないので、それらと同じ文を使う接続では意味を持ちません。
type Health struct {
	Setups           int
	SetupNotices     int
	Pings            int
	Unassigned       int
	UnmatchedNotices int
	UnlistedShapes   int
	BatchMismatch    int
	PrepareMismatch  int
}

// Collector は、DriverTracer を包み、ctx の区間へ操作を記録します。包んだ tracer に渡すときは、一覧に無い文を固定の文字列に
// 置き換え、引数を除き、エラーは分類だけを残した写しにします。
type Collector struct {
	DriverTracer

	probe     SpanProbe
	shapes    map[string]bool
	setup     map[string]bool
	observers func() []string

	mu      sync.Mutex
	stopped bool
	conns   map[*pgconn.PgConn]*connection
	health  Health
}

// Options は、Collector の構成です。Shapes は記録してよい文、Setup は接続を貸し出す前に流す確認の文です。
// Observers は、区間を始めるときに、実際に接続に付いている観測器の名前を返します。
type Options struct {
	Probe     SpanProbe
	Shapes    []string
	Setup     []string
	Observers func() []string
}

type connection struct {
	lent    bool
	current *operation
	seen    map[string]bool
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
		caseID: caseID, subCaseID: subCaseID, observers: c.observers(), rootSpanID: c.probe.ID(ctx),
		attempt: 1, conns: map[*pgconn.PgConn]int{},
	}
	return context.WithValue(ctx, sectionKey{}, sec), sec
}

// Health は、いまの件数を返します。
func (c *Collector) Health() Health {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.health
}

// Stop は、以後に始まる操作と届く通知の記録をやめます。包んだ tracer は動き続けます。
func (c *Collector) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
}

// OnNotice は、サーバーが実行した文の記録を、同じ接続で実行中の操作に結びます。
func (c *Collector) OnNotice(conn *pgconn.PgConn, n *pgconn.Notice) {
	m := statementNotice.FindStringSubmatch(n.Message)
	if m == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	cn := c.connectionOf(conn)
	switch {
	case m[1] == pingSQL:
		c.health.Pings++
	case !cn.lent && c.setup[m[1]]:
		c.health.SetupNotices++
	case cn.current != nil && cn.current.section.executed(cn.current, m[1]):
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
	before := c.probe.ID(ctx)
	return c.attach(c.DriverTracer.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: shape}), op, before)
}

// TraceQueryEnd は、結果を記録し、包んだ tracer の終了を、エラーの写しで呼びます。
func (c *Collector) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	c.DriverTracer.TraceQueryEnd(ctx, conn, pgx.TraceQueryEndData{CommandTag: data.CommandTag, Err: RedactError(data.Err)})
	op, _ := ctx.Value(operationKey{}).(*operation)
	if op == nil {
		return
	}
	c.release(conn.PgConn(), op)
	c.checkPrepares(conn.PgConn(), op)
	op.section.finish(op, data.CommandTag, data.Err)
}

// TraceBatchStart は、Batch の呼び出しと中の文を記録し、包んだ tracer の開始を、引数を除いた写しで呼びます。
func (c *Collector) TraceBatchStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	redacted := &pgx.Batch{}
	statements := make([]batchStatement, 0, data.Batch.Len())
	for _, q := range data.Batch.QueuedQueries {
		shape := c.shapeOf(q.SQL)
		redacted.Queue(shape)
		statements = append(statements, batchStatement{
			wire: q.SQL, base: Event{SQLShape: shape, BindCount: bindCount(q.Arguments)},
		})
	}
	op := c.assign(ctx, conn.PgConn(), "", "", 0)
	if op != nil {
		op.section.queue(op, statements)
	}
	before := c.probe.ID(ctx)
	return c.attach(c.DriverTracer.TraceBatchStart(ctx, conn, pgx.TraceBatchStartData{Batch: redacted}), op, before)
}

// TraceBatchQuery は、Batch の次の文の結果を記録し、包んだ tracer を、引数を除いた写しで呼びます。
func (c *Collector) TraceBatchQuery(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchQueryData) {
	before := len(c.probe.BatchQueries(ctx))
	c.DriverTracer.TraceBatchQuery(ctx, conn, pgx.TraceBatchQueryData{
		SQL: c.shapeOf(data.SQL), CommandTag: data.CommandTag, Err: RedactError(data.Err), ReadStartTime: data.ReadStartTime,
	})
	if op, _ := ctx.Value(operationKey{}).(*operation); op != nil {
		if !op.section.expectsNext(op, data.SQL) {
			c.countBatchMismatch()
		}
		op.section.finishBatchQuery(op, data.CommandTag, data.Err, c.probe.BatchQueries(ctx)[before:])
	}
}

// TraceBatchEnd は、Batch の結果を記録し、包んだ tracer の終了を呼びます。結果が読まれなかった文は、
// サーバーの拒否の後なら実行していないもの、そうでなければ不明とします。
func (c *Collector) TraceBatchEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchEndData) {
	c.DriverTracer.TraceBatchEnd(ctx, conn, pgx.TraceBatchEndData{Err: RedactError(data.Err)})
	if op, _ := ctx.Value(operationKey{}).(*operation); op != nil {
		c.release(conn.PgConn(), op)
		op.section.finish(op, pgconn.CommandTag{}, data.Err)
	}
}

// TraceCopyFromStart は、COPY の呼び出しを記録し、包んだ tracer の開始を呼びます。一覧に無い COPY の表と列は渡しません。
func (c *Collector) TraceCopyFromStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceCopyFromStartData) context.Context {
	wire := copyStatement(data)
	shape := c.shapeOf(wire)
	if shape != wire {
		data = pgx.TraceCopyFromStartData{TableName: pgx.Identifier{shape}}
	}
	op := c.assign(ctx, conn.PgConn(), wire, shape, 0)
	if op != nil {
		op.section.mu.Lock()
		op.copying = true
		op.section.mu.Unlock()
	}
	before := c.probe.ID(ctx)
	return c.attach(c.DriverTracer.TraceCopyFromStart(ctx, conn, data), op, before)
}

// TraceCopyFromEnd は、COPY の結果を記録し、包んだ tracer の終了を呼びます。
func (c *Collector) TraceCopyFromEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceCopyFromEndData) {
	c.DriverTracer.TraceCopyFromEnd(ctx, conn, pgx.TraceCopyFromEndData{CommandTag: data.CommandTag, Err: RedactError(data.Err)})
	if op, _ := ctx.Value(operationKey{}).(*operation); op != nil {
		c.release(conn.PgConn(), op)
		op.section.finish(op, data.CommandTag, data.Err)
	}
}

// TracePrepareStart は、包んだ tracer の開始を呼びます。一覧に無い文は、固定の文字列に置き換えます。
// 操作の外で直接呼ばれた準備は記録できないので、Unassigned に数えます。
func (c *Collector) TracePrepareStart(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareStartData) context.Context {
	if _, inside := ctx.Value(operationKey{}).(*operation); !inside {
		c.countUnassigned()
	}
	shape := c.shapeOf(data.SQL)
	before := c.probe.ID(ctx)
	ctx = c.DriverTracer.TracePrepareStart(ctx, conn, pgx.TracePrepareStartData{SQL: shape})
	if op, _ := ctx.Value(operationKey{}).(*operation); op != nil {
		op.section.mu.Lock()
		if span := c.spanOf(ctx, before); span != nil {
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
	if op.copying && data.Err != nil {
		c.release(conn.PgConn(), op)
	}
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
	return c.assign(ctx, conn, data.SQL, shape, bindCount(data.Args)), shape
}

func (c *Collector) assign(ctx context.Context, conn *pgconn.PgConn, wire, shape string, binds int) *operation {
	sec := sectionOf(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil
	}
	if sec == nil {
		c.health.Unassigned++
		return nil
	}
	op := sec.start(conn, wire, shape, binds)
	c.connectionOf(conn).current = op
	return op
}

func (c *Collector) attach(ctx context.Context, op *operation, before string) context.Context {
	if op != nil {
		op.section.mu.Lock()
		op.span = c.spanOf(ctx, before)
		if op.span != nil && c.probe.Lineage != nil {
			op.span.parentName, op.span.inRequest = c.probe.Lineage(ctx, op.section.rootSpanID)
		}
		op.section.mu.Unlock()
	}
	return context.WithValue(ctx, operationKey{}, op)
}

func (c *Collector) release(conn *pgconn.PgConn, op *operation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cn := c.connectionOf(conn); cn.current == op {
		cn.current = nil
	}
}

func (c *Collector) checkPrepares(conn *pgconn.PgConn, op *operation) {
	binds, prepared := op.section.preparation(op)
	c.mu.Lock()
	defer c.mu.Unlock()
	cn := c.connectionOf(conn)
	want := one(binds > 0 && !cn.seen[op.wire])
	cn.seen[op.wire] = true
	c.health.PrepareMismatch += one(prepared != want)
}

func (c *Collector) countUnassigned() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.health.Unassigned += one(!c.stopped)
}

func (c *Collector) countBatchMismatch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.health.BatchMismatch++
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
		cn = &connection{seen: map[string]bool{}}
		c.conns[conn] = cn
	}
	return cn
}

func (c *Collector) spanOf(ctx context.Context, before string) *tracedSpan {
	id := c.probe.ID(ctx)
	if id == before || !c.probe.Recording(ctx) {
		return nil
	}
	return &tracedSpan{id: id, parent: c.probe.Parent(ctx), recording: func() bool { return c.probe.Recording(ctx) }}
}

func copyStatement(data pgx.TraceCopyFromStartData) string {
	columns := make([]string, 0, len(data.ColumnNames))
	for _, name := range data.ColumnNames {
		columns = append(columns, pgx.Identifier{name}.Sanitize())
	}
	return "copy " + data.TableName.Sanitize() + " ( " + strings.Join(columns, ", ") + " ) from stdin binary;"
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
