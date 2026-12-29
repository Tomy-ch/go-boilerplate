package sqlaudit

import (
	"context"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	listedSQL = "SELECT $1::text"
	setupSQL  = "SELECT current_schemas(false)"

	listedCopy = `copy "t" ( "a", "b" ) from stdin binary;`
)

type spanKey struct{}

type fakeSpan struct {
	id       string
	parent   string
	open     bool
	children []bool
}

type fakeTracer struct {
	DriverTracer

	queries  []pgx.TraceQueryStartData
	prepares []pgx.TracePrepareStartData
	batches  []*pgx.Batch
	copies   []pgx.TraceCopyFromStartData
	errs     []error
	acquired int
	detached bool
}

func (f *fakeTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	f.queries = append(f.queries, d)
	return f.open(ctx, "query")
}

func (f *fakeTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) TracePrepareStart(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareStartData) context.Context {
	f.prepares = append(f.prepares, d)
	return f.open(ctx, "prepare")
}

func (f *fakeTracer) TracePrepareEnd(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
	f.acquired++
}

func (f *fakeTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	f.batches = append(f.batches, d.Batch)
	return f.open(ctx, "batch")
}

func (f *fakeTracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchQueryData) {
	f.queries = append(f.queries, pgx.TraceQueryStartData{SQL: d.SQL, Args: d.Args})
	f.errs = append(f.errs, d.Err)
	if s, ok := ctx.Value(spanKey{}).(*fakeSpan); ok {
		s.children = append(s.children, true)
	}
}

func (f *fakeTracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceCopyFromStartData) context.Context {
	f.copies = append(f.copies, d)
	return f.open(ctx, "copy")
}

func (f *fakeTracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceCopyFromEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) open(ctx context.Context, id string) context.Context {
	parent := "elsewhere"
	if !f.detached {
		parent = fakeProbe().ID(ctx)
	}
	return context.WithValue(ctx, spanKey{}, &fakeSpan{id: id, parent: parent, open: true})
}

func closeSpan(ctx context.Context) {
	if s, ok := ctx.Value(spanKey{}).(*fakeSpan); ok {
		s.open = false
	}
}

func fakeProbe() SpanProbe {
	return SpanProbe{
		ID: func(ctx context.Context) string {
			if s, ok := ctx.Value(spanKey{}).(*fakeSpan); ok {
				return s.id
			}
			return ""
		},
		Parent: func(ctx context.Context) string {
			if s, ok := ctx.Value(spanKey{}).(*fakeSpan); ok {
				return s.parent
			}
			return ""
		},
		Recording: func(ctx context.Context) bool {
			s, ok := ctx.Value(spanKey{}).(*fakeSpan)
			return ok && s.open
		},
		BatchQueries: func(ctx context.Context) []bool {
			if s, ok := ctx.Value(spanKey{}).(*fakeSpan); ok {
				return s.children
			}
			return nil
		},
	}
}

func newFakeCollector() (*Collector, *fakeTracer) {
	inner := &fakeTracer{}
	return NewCollector(inner, Options{
		Probe: fakeProbe(), Shapes: []string{"begin", "commit", listedSQL, listedCopy}, Setup: []string{setupSQL}, Observers: allObservers,
	}), inner
}

func requestContext() context.Context {
	return context.WithValue(context.Background(), spanKey{}, &fakeSpan{id: "request", open: true})
}

func lend(c *Collector, conn *pgx.Conn) {
	c.TraceAcquireEnd(context.Background(), nil, pgxpool.TraceAcquireEndData{Conn: conn})
}

func TestNewCollector(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備を含む 1 つの文を、呼び出しから結果まで順に記録する", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")

			opCtx := c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL, Args: []any{"a"}})
			prepCtx := c.TracePrepareStart(opCtx, conn, pgx.TracePrepareStartData{SQL: listedSQL})
			c.TracePrepareEnd(prepCtx, conn, pgx.TracePrepareEndData{})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "execute stmtcache_1: " + listedSQL})
			c.TraceQueryEnd(opCtx, conn, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag("SELECT 1")})

			r := sec.Record("none", nil, nil)
			assert.Equal(t, []string{KindCall, KindPrepare, KindReached + ":" + EvidenceStatementLog, KindResult}, kindsOf(r))
			assert.Equal(t, []Span{
				{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true},
				{OpSeq: 1, Kind: SpanPrepare, Parent: ParentOp, Ended: true},
			}, r.Spans)
			assert.Equal(t, allObservers(), r.Observers)
			assert.Equal(t, Health{}, c.Health())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した ctx が正しくても、span が別の親の下に作られていれば、ほかの親とする", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			inner.detached = true
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			c.TracePrepareStart(opCtx, conn, pgx.TracePrepareStartData{SQL: listedSQL})
			assert.Equal(t, []Span{
				{OpSeq: 1, Kind: SpanOp, Parent: ParentOther}, {OpSeq: 1, Kind: SpanPrepare, Parent: ParentOther},
			}, sec.Record("", nil, nil).Spans)
		})
	})
}

func TestCollector_WithCase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間ごとに操作と番号を分ける", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			first, secA := c.WithCase(requestContext(), "T1", "a")
			second, secB := c.WithCase(requestContext(), "T1", "b")
			c.TraceQueryStart(first, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			c.TraceQueryStart(second, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			assert.Equal(t, "a", secA.Record("", nil, nil).Events[0].SubCaseID)
			assert.Equal(t, "b", secB.Record("", nil, nil).Events[0].SubCaseID)
			assert.Equal(t, 1, secB.Record("", nil, nil).Events[0].OpSeq)
		})
	})
}

func TestCollector_Health(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間の無い文と、一覧に無い文を数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			c.TraceQueryStart(context.Background(), conn, pgx.TraceQueryStartData{SQL: "SELECT '" + canary + "'"})
			assert.Equal(t, Health{Unassigned: 1, UnlistedShapes: 1}, c.Health())
		})
	})
}

func TestCollector_OnNotice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Ping と、文の記録でない通知は、操作に結ばない", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: " + pingSQL})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "duration: 1 ms"})
			assert.Equal(t, Health{Pings: 1}, c.Health())
		})

		t.Run("確認の文の記録は、貸し出す前だけ準備とし、貸し出した後は結べない記録に数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			notice := &pgconn.Notice{Message: "statement: " + setupSQL}
			c.OnNotice(conn.PgConn(), notice)
			assert.Equal(t, Health{SetupNotices: 1}, c.Health())
			lend(c, conn)
			c.OnNotice(conn.PgConn(), notice)
			assert.Equal(t, Health{SetupNotices: 1, UnmatchedNotices: 1}, c.Health())
		})

		t.Run("引数なしの文の記録も結ぶ", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: "begin"})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: begin"})
			assert.Contains(t, kindsOf(sec.Record("", nil, nil)), KindReached+":"+EvidenceStatementLog)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中の文と違う記録や、終わった後の記録は、結ばずに数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: "begin"})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: commit"})
			c.TraceQueryEnd(opCtx, conn, pgx.TraceQueryEndData{})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: begin"})
			assert.Equal(t, 2, c.Health().UnmatchedNotices)
			assert.Equal(t, []string{KindCall, KindResult}, kindsOf(sec.Record("", nil, nil)))
		})
	})
}

func TestCollector_TraceAcquireEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("貸し出した後は、確認と同じ文でも準備とは扱わない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: setupSQL})
			assert.Empty(t, sec.Record("", nil, nil).Events)
			lend(c, conn)
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: setupSQL})
			assert.Len(t, sec.Record("", nil, nil).Events, 1)
			assert.Equal(t, 1, c.Health().Setups)
			assert.Equal(t, 1, inner.acquired)
		})

		t.Run("接続を得られなかった通知でも、包んだ tracer へ渡す", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TraceAcquireEnd(context.Background(), nil, pgxpool.TraceAcquireEndData{Err: context.Canceled})
			assert.Equal(t, 1, inner.acquired)
			assert.Empty(t, c.conns)
		})
	})
}

func TestCollector_TraceQueryStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、引数を渡さず、一覧に無い文は固定の文字列にする", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL, Args: []any{canary}})
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: "SELECT '" + canary + "'"})
			assert.Equal(t, []pgx.TraceQueryStartData{{SQL: listedSQL}, {SQL: unlistedShape}}, inner.queries)
			events := sec.Record("", nil, nil).Events
			assert.Equal(t, 1, events[0].BindCount)
			assert.Equal(t, unlistedShape, events[1].SQLShape)
		})
	})
}

func TestCollector_TraceQueryEnd(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、値を含むエラー文を渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			c.TraceQueryEnd(opCtx, conn, pgx.TraceQueryEndData{Err: &pgconn.PgError{Severity: "ERROR", Code: "22P02", Message: canary}})
			require.Len(t, inner.errs, 1)
			assert.NotContains(t, inner.errs[0].Error(), canary)
			assert.Equal(t, "22P02", sec.ops[0].result.SQLState)
		})

		t.Run("区間の無い呼び出しでも、包んだ tracer を終わらせる", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TraceQueryEnd(context.Background(), &pgx.Conn{}, pgx.TraceQueryEndData{})
			assert.Len(t, inner.errs, 1)
		})
	})
}

func TestCollector_TracePrepareStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、準備の名前を渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TracePrepareStart(context.Background(), &pgx.Conn{}, pgx.TracePrepareStartData{Name: canary, SQL: listedSQL})
			assert.Equal(t, []pgx.TracePrepareStartData{{SQL: listedSQL}}, inner.prepares)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作の外で直接呼ばれた準備は、記録できないものとして数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			c.TracePrepareStart(ctx, &pgx.Conn{}, pgx.TracePrepareStartData{SQL: listedSQL})
			assert.Equal(t, 1, c.Health().Unassigned)
			assert.Empty(t, sec.Record("", nil, nil).Events)
		})
	})
}

func TestCollector_TracePrepareEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すでに準備済みだった呼び出しは記録しない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			c.TracePrepareEnd(c.TracePrepareStart(opCtx, conn, pgx.TracePrepareStartData{SQL: listedSQL}), conn,
				pgx.TracePrepareEndData{AlreadyPrepared: true})
			assert.Equal(t, []string{KindCall}, kindsOf(sec.Record("", nil, nil)))
			assert.Len(t, inner.errs, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、値を含むエラー文を渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TracePrepareEnd(context.Background(), &pgx.Conn{}, pgx.TracePrepareEndData{Err: xerrors.New(canary)})
			require.Len(t, inner.errs, 1)
			assert.NotContains(t, inner.errs[0].Error(), canary)
		})

		t.Run("準備で失敗した COPY は接続から外れ、後から届く同じ COPY の記録を結ばない", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, _ := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceCopyFromStart(ctx, conn, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"t"}, ColumnNames: []string{"a", "b"}})
			prepCtx := c.TracePrepareStart(opCtx, conn, pgx.TracePrepareStartData{SQL: listedSQL})
			c.TracePrepareEnd(prepCtx, conn, pgx.TracePrepareEndData{Err: &pgconn.PgError{Severity: "ERROR", Code: "42703"}})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: " + listedCopy})
			assert.Equal(t, 1, c.Health().UnmatchedNotices)
		})
	})
}

func TestCollector_begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("貸し出す前でも、確認の文でなければ区間の操作として記録する", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			ctx, _ := c.WithCase(requestContext(), "T1", "main")
			op, shape := c.begin(ctx, nil, pgx.TraceQueryStartData{SQL: listedSQL})
			assert.NotNil(t, op)
			assert.Equal(t, listedSQL, shape)
			assert.Equal(t, 0, c.Health().Setups)
		})
	})
}

func TestCollector_shapeOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧と確認の文はそのまま、ほかは固定の文字列", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			assert.Equal(t, listedSQL, c.shapeOf(listedSQL))
			assert.Equal(t, setupSQL, c.shapeOf(setupSQL))
			assert.Equal(t, unlistedShape, c.shapeOf(listedSQL+" "))
		})
	})
}

func TestCollector_connectionOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ接続には同じ状態を返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgconn.PgConn{}
			c.connectionOf(conn).lent = true
			assert.True(t, c.connectionOf(conn).lent)
			assert.False(t, c.connectionOf(&pgconn.PgConn{}).lent)
		})
	})
}

func TestCollector_spanOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		c, _ := newFakeCollector()

		t.Run("包んだ tracer が span を始めなければ、親の span を操作の span としない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, c.spanOf(requestContext(), "request"))
		})

		t.Run("記録しない span は無いものとする", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, c.spanOf(context.WithValue(context.Background(), spanKey{}, &fakeSpan{id: "x"}), "request"))
		})
	})
}

func Test_bindCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドライバーへの指定を除いて数え、NULL は数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 2, bindCount([]any{
				pgx.QueryResultFormatsByOID{}, pgx.QueryResultFormats{1}, pgx.QueryExecModeExec, "a", nil,
			}))
		})
	})
}

func TestCollector_Stop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("止めた後の文は、包んだ tracer にだけ届き、欠けた記録として残らない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: listedSQL})
			c.Stop()
			c.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: "begin"})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: begin"})
			assert.Len(t, sec.Record("", nil, nil).Events, 1)
			assert.Len(t, inner.queries, 2)
			assert.Equal(t, Health{}, c.Health())
		})
	})
}

func TestCollector_TraceBatchStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、件数を保ち、引数と一覧に無い文を除いた写しを渡す", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			b := &pgx.Batch{}
			b.Queue(listedSQL, canary)
			b.Queue("SELECT '" + canary + "'")
			c.TraceBatchStart(ctx, conn, pgx.TraceBatchStartData{Batch: b})
			require.Len(t, inner.batches, 1)
			require.Equal(t, 2, inner.batches[0].Len())
			assert.Equal(t, listedSQL, inner.batches[0].QueuedQueries[0].SQL)
			assert.Empty(t, inner.batches[0].QueuedQueries[0].Arguments)
			assert.Equal(t, unlistedShape, inner.batches[0].QueuedQueries[1].SQL)
			assert.Equal(t, []any{canary}, b.QueuedQueries[0].Arguments)
			assert.Len(t, sec.Record("", nil, nil).Events, 3)
		})
	})
}

func TestCollector_TraceBatchQuery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("増えた子の span をその文に結び、引数とエラー文は渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			b := &pgx.Batch{}
			b.Queue(listedSQL, canary)
			b.Queue(listedSQL, canary)
			opCtx := c.TraceBatchStart(ctx, conn, pgx.TraceBatchStartData{Batch: b})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "execute s: " + listedSQL})
			c.TraceBatchQuery(opCtx, conn, pgx.TraceBatchQueryData{SQL: listedSQL, Args: []any{canary}})
			c.TraceBatchQuery(opCtx, conn, pgx.TraceBatchQueryData{SQL: listedSQL, Err: xerrors.New(canary)})
			assert.Equal(t, []pgx.TraceQueryStartData{{SQL: listedSQL}, {SQL: listedSQL}}, inner.queries)
			assert.NotContains(t, inner.errs[1].Error(), canary)
			assert.Equal(t, []Span{
				{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest},
				{OpSeq: 1, BatchSeq: 1, Kind: SpanBatchQuery, Parent: ParentOp, Ended: true},
				{OpSeq: 1, BatchSeq: 2, Kind: SpanBatchQuery, Parent: ParentOp, Ended: true},
			}, sec.Record("", nil, nil).Spans)
			assert.Equal(t, Health{}, c.Health())
		})

		t.Run("一覧に無い文は、包んだ tracer に固定の文字列で渡す", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TraceBatchQuery(context.Background(), &pgx.Conn{}, pgx.TraceBatchQueryData{SQL: "SELECT '" + canary + "'"})
			assert.Equal(t, []pgx.TraceQueryStartData{{SQL: unlistedShape}}, inner.queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次の文と違う文の結果が届けば数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, _ := c.WithCase(requestContext(), "T1", "main")
			b := &pgx.Batch{}
			b.Queue(listedSQL, 1)
			opCtx := c.TraceBatchStart(ctx, conn, pgx.TraceBatchStartData{Batch: b})
			c.TraceBatchQuery(opCtx, conn, pgx.TraceBatchQueryData{SQL: "begin"})
			assert.Equal(t, 1, c.Health().BatchMismatch)
		})
	})
}

func TestCollector_TraceBatchEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 回の終わりを通知の回数にだけ残す", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			b := &pgx.Batch{}
			b.Queue(listedSQL, 1)
			opCtx := c.TraceBatchStart(ctx, conn, pgx.TraceBatchStartData{Batch: b})
			for range 2 {
				c.TraceBatchEnd(opCtx, conn, pgx.TraceBatchEndData{Err: &pgconn.PgError{Severity: "ERROR", Code: "42601", Message: canary}})
			}
			assert.Len(t, inner.errs, 2)
			assert.NotContains(t, inner.errs[0].Error(), canary)
			assert.Equal(t, []EndNotice{{OpSeq: 1, Count: 2}}, sec.Record("", nil, nil).EndNotices)
			assert.Nil(t, c.connectionOf(conn.PgConn()).current)
		})
	})
}

func TestCollector_TraceCopyFromStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧に無い COPY の表と列は、包んだ tracer に渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			listed := pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"t"}, ColumnNames: []string{"a", "b"}}
			c.TraceCopyFromStart(ctx, conn, listed)
			c.TraceCopyFromStart(ctx, conn, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{canary}, ColumnNames: []string{canary}})
			assert.Equal(t, []pgx.TraceCopyFromStartData{listed, {TableName: pgx.Identifier{unlistedShape}}}, inner.copies)
			events := sec.Record("", nil, nil).Events
			assert.Equal(t, listedCopy, events[0].SQLShape)
			assert.Equal(t, unlistedShape, events[1].SQLShape)
		})
	})
}

func TestCollector_TraceCopyFromEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行の記録と影響行数を COPY に結ぶ", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			conn := &pgx.Conn{}
			lend(c, conn)
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			opCtx := c.TraceCopyFromStart(ctx, conn, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"t"}, ColumnNames: []string{"a", "b"}})
			c.OnNotice(conn.PgConn(), &pgconn.Notice{Message: "statement: " + listedCopy})
			c.TraceCopyFromEnd(opCtx, conn, pgx.TraceCopyFromEndData{CommandTag: pgconn.NewCommandTag("COPY 2")})
			assert.Equal(t, []error{nil}, inner.errs)
			r := sec.Record("", nil, nil)
			assert.Equal(t, []string{KindCall, KindReached + ":" + EvidenceStatementLog, KindResult}, kindsOf(r))
			assert.Equal(t, new(int64(2)), r.Events[2].RowsAffected)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んだ tracer には、値を含むエラー文を渡さない", func(t *testing.T) {
			t.Parallel()
			c, inner := newFakeCollector()
			c.TraceCopyFromEnd(context.Background(), &pgx.Conn{}, pgx.TraceCopyFromEndData{Err: xerrors.New(canary)})
			require.Len(t, inner.errs, 1)
			assert.NotContains(t, inner.errs[0].Error(), canary)
		})
	})
}

func TestCollector_countUnassigned(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("収集を止めた後は数えない", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			c.countUnassigned()
			c.Stop()
			c.countUnassigned()
			assert.Equal(t, Health{Unassigned: 1}, c.Health())
		})
	})
}

func TestCollector_countBatchMismatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの異常とは分けて数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			c.countBatchMismatch()
			assert.Equal(t, Health{BatchMismatch: 1}, c.Health())
		})
	})
}

func TestCollector_assign(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間の無い ctx の操作は、結ばずに数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			assert.Nil(t, c.assign(context.Background(), nil, "begin", "begin", 0))
			assert.Equal(t, 1, c.Health().Unassigned)
		})
	})
}

func TestCollector_attach(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作が無くても、同じ形の ctx を返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			op, ok := c.attach(context.Background(), nil, "").Value(operationKey{}).(*operation)
			assert.True(t, ok)
			assert.Nil(t, op)
		})

		t.Run("区間の親の span を渡して、直接の親の名前と、要求の中かを操作に残す", func(t *testing.T) {
			t.Parallel()
			probe := fakeProbe()
			probe.Lineage = func(_ context.Context, rootID string) (string, bool) { return "layer.pkg.Func", rootID == "request" }
			c := NewCollector(&fakeTracer{}, Options{Probe: probe, Shapes: []string{listedSQL}, Observers: allObservers})
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			op := sec.start(nil, listedSQL, listedSQL, 0)
			c.attach(context.WithValue(ctx, spanKey{}, &fakeSpan{id: "query", parent: "usecase", open: true}), op, "usecase")
			require.NotNil(t, op.span)
			assert.Equal(t, "layer.pkg.Func", op.span.parentName)
			assert.True(t, op.span.inRequest)
		})

		t.Run("要求の外の span なら、要求の外と操作に残す", func(t *testing.T) {
			t.Parallel()
			probe := fakeProbe()
			probe.Lineage = func(context.Context, string) (string, bool) { return "layer.pkg.Func", false }
			c := NewCollector(&fakeTracer{}, Options{Probe: probe, Shapes: []string{listedSQL}, Observers: allObservers})
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			op := sec.start(nil, listedSQL, listedSQL, 0)
			c.attach(context.WithValue(ctx, spanKey{}, &fakeSpan{id: "query", parent: "usecase", open: true}), op, "usecase")
			require.NotNil(t, op.span)
			assert.False(t, op.span.inRequest)
		})
	})
}

func TestCollector_release(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中の操作が替わっていれば外さない", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			ctx, sec := c.WithCase(requestContext(), "T1", "main")
			first := sec.start(nil, "begin", "begin", 0)
			second := c.assign(ctx, nil, "commit", "commit", 0)
			c.release(nil, first)
			assert.Same(t, second, c.connectionOf(nil).current)
			c.release(nil, second)
			assert.Nil(t, c.connectionOf(nil).current)
		})
	})
}

func TestCollector_checkPrepares(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数のある文は、接続ごとに初めの 1 回だけ準備を求める", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			sec := newSection()
			run := func(binds, prepares int) int {
				op := sec.start(nil, "a", "a", binds)
				for range prepares {
					sec.finishPrepare(op, "a", nil)
				}
				before := c.Health().PrepareMismatch
				c.checkPrepares(nil, op)
				return c.Health().PrepareMismatch - before
			}
			assert.Equal(t, []int{0, 0, 1}, []int{run(1, 1), run(1, 0), run(1, 1)})
			assert.Equal(t, 0, run(0, 0))
		})

		t.Run("引数のある文の初回に準備が無ければ、合わないものとして数える", func(t *testing.T) {
			t.Parallel()
			c, _ := newFakeCollector()
			c.checkPrepares(nil, newSection().start(nil, "a", "a", 1))
			assert.Equal(t, 1, c.Health().PrepareMismatch)
		})
	})
}

func Test_copyStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表と列を、サーバーへ送る形にそろえる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, listedCopy, copyStatement(pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"t"}, ColumnNames: []string{"a", "b"}}))
		})
	})
}
