package audit

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	listedSQL = "SELECT $1::text"
	setupSQL  = "SELECT current_schemas(false)"
)

type spanKey struct{}

type fakeSpan struct {
	id   string
	open bool
}

type fakeTracer struct {
	DriverTracer

	queries  []pgx.TraceQueryStartData
	prepares []pgx.TracePrepareStartData
	errs     []error
	acquired int
}

func (f *fakeTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	f.queries = append(f.queries, d)
	return context.WithValue(ctx, spanKey{}, &fakeSpan{id: "query", open: true})
}

func (f *fakeTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) TracePrepareStart(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareStartData) context.Context {
	f.prepares = append(f.prepares, d)
	return context.WithValue(ctx, spanKey{}, &fakeSpan{id: "prepare", open: true})
}

func (f *fakeTracer) TracePrepareEnd(ctx context.Context, _ *pgx.Conn, d pgx.TracePrepareEndData) {
	f.errs = append(f.errs, d.Err)
	closeSpan(ctx)
}

func (f *fakeTracer) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
	f.acquired++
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
		Recording: func(ctx context.Context) bool {
			s, ok := ctx.Value(spanKey{}).(*fakeSpan)
			return ok && s.open
		},
	}
}

func newFakeCollector() (*Collector, *fakeTracer) {
	inner := &fakeTracer{}
	return NewCollector(inner, Options{
		Probe: fakeProbe(), Shapes: []string{"begin", "commit", listedSQL}, Setup: []string{setupSQL}, Observers: allObservers(),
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
