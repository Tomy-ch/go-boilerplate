package txpoc_test

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/audit"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const auditTextParam = "SELECT $1::text"

func TestAuditPoCBatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A14 同じ文の 2 回の実行を 2 件とし、準備は 1 回目だけに記録する", auditRepeatedStatement)
		t.Run("A15 Batch の成功・拒否・手元の失敗・準備の失敗を、文ごとに分けて記録する", auditBatches)
		t.Run("A16 COPY の成功と準備の失敗を記録する", auditCopies)
	})
}

func auditRepeatedStatement(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A14", envOptions{})
	ctx, sec := env.section(context.Background(), t, mainSection)

	require.NoError(t, env.withPgxConn(ctx, func(c *pgx.Conn) error {
		for n := range 2 {
			if _, err := c.Exec(ctx, auditIntParam, n); err != nil {
				return err
			}
		}
		return nil
	}))

	env.shutdown(t)
	observed := sec.Record(decisionNone, nil, nil)
	roundTrips := 0
	for _, e := range observed.Events {
		if e.Kind == audit.KindPrepare || e.Evidence == audit.EvidenceStatementLog {
			roundTrips++
		}
	}
	env.verify(t, sec.Record(decisionNone, nil, map[string]any{"approxRoundTrips": roundTrips}))
}

func auditBatch(t *testing.T, subCaseID string, run func(context.Context, *pgx.Conn) error) (*auditEnv, audit.Record) {
	t.Helper()
	env := newAuditEnv(t, "A15", envOptions{})
	ctx, sec := env.section(context.Background(), t, subCaseID)
	require.NoError(t, env.withPgxConn(ctx, func(c *pgx.Conn) error { return run(ctx, c) }))
	env.shutdown(t)
	env.requireHealthy(t)
	return env, sec.Record(decisionNone, nil, map[string]any{"statementsWhileClosing": sec.StatementsWhileClosing()})
}

func auditBatches(t *testing.T) {
	t.Parallel()
	var rejectedErr, scanErr, prepareErr error

	_, ok := auditBatch(t, "ok", func(ctx context.Context, c *pgx.Conn) error {
		b := &pgx.Batch{}
		b.Queue(auditTextParam, "first")
		b.Queue(auditTextParam, "second")
		b.Queue(auditIntParam, 3)
		br := c.SendBatch(ctx, b)
		for range b.Len() {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return err
			}
		}
		return br.Close()
	})
	_, rejected := auditBatch(t, "rejected", func(ctx context.Context, c *pgx.Conn) error {
		b := &pgx.Batch{}
		b.Queue(auditIntParam, 1)
		b.Queue("SELECT 1 / $1::int4", 0)
		b.Queue(auditIntParam, 3)
		rejectedErr = c.SendBatch(ctx, b).Close()
		return nil
	})
	_, readFailed := auditBatch(t, "readFailed", func(ctx context.Context, c *pgx.Conn) error {
		b := &pgx.Batch{}
		b.Queue(auditTextParam, "not a number")
		b.Queue(auditTextParam, "second")
		br := c.SendBatch(ctx, b)
		var n int
		scanErr = br.QueryRow().Scan(&n)
		_ = br.Close()
		return nil
	})
	env, prepareFailed := auditBatch(t, "prepareFailed", func(ctx context.Context, c *pgx.Conn) error {
		b := &pgx.Batch{}
		b.Queue(auditIntParam, 1)
		b.Queue("SELEC $1::int4", 2)
		prepareErr = c.SendBatch(ctx, b).Close()
		return nil
	})

	require.Error(t, rejectedErr)
	require.Error(t, scanErr)
	require.Error(t, prepareErr)
	env.verify(t, ok, rejected, readFailed, prepareFailed)
}

func auditCopies(t *testing.T) {
	t.Parallel()
	key := uniqueKey(t)

	copied := newAuditEnv(t, "A16", envOptions{})
	ctx, sec := copied.section(context.Background(), t, "ok")
	require.NoError(t, copied.withPgxConn(ctx, func(c *pgx.Conn) error {
		_, err := c.CopyFrom(ctx, pgx.Identifier{"outbox"},
			[]string{"aggregate_type", "aggregate_id", "event_type", "payload", "delivery_channel"},
			pgx.CopyFromRows([][]any{{"txpoc", key, "txpoc.v1", "{}", "http"}, {"txpoc", key, "txpoc.v1", "{}", "http"}}))
		return err
	}))
	copied.shutdown(t)
	copied.requireHealthy(t)
	ok := sec.Record(decisionNone, copied.outbox(t, key), nil)

	env := newAuditEnv(t, "A16", envOptions{})
	badCtx, badSec := env.section(context.Background(), t, "prepareFailed")
	var copyErr error
	require.NoError(t, env.withPgxConn(badCtx, func(c *pgx.Conn) error {
		_, copyErr = c.CopyFrom(badCtx, pgx.Identifier{"outbox"}, []string{"no_such_column"}, pgx.CopyFromRows([][]any{{"x"}}))
		return nil
	}))
	assert.Error(t, copyErr)
	env.shutdown(t)
	env.verify(t, ok, badSec.Record(decisionNone, nil, nil))
}
