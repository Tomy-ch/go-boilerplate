package live_test

import (
	"context"
	"encoding/json"
	"flag"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/audit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const auditCanaryNumber = 1831000719

var auditCanary = flag.String("auditpoc.canary", auditMarker, "prefix of the values the secrecy case looks for")

type canaries struct{ bind, raw, failure string }

type countingGormLogger struct{ traces atomic.Int64 }

func (l *countingGormLogger) LogMode(logger.LogLevel) logger.Interface { return l }

func (*countingGormLogger) Info(context.Context, string, ...any) {}

func (*countingGormLogger) Warn(context.Context, string, ...any) {}

func (*countingGormLogger) Error(context.Context, string, ...any) {}

func (l *countingGormLogger) Trace(context.Context, time.Time, func() (string, int64), error) {
	l.traces.Add(1)
}

func TestAuditPoCSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A19 引数・直接書いた値・エラー文・整数のどれも、ログ・trace・メトリクス・記録に残らない", auditSecrets)
	})
}

// canaries は、サーバーのログへ文とエラーを出さない接続からだけ、検査用の値を渡します。
func (e *liveEnv) canaries(t *testing.T, prefix string) canaries {
	t.Helper()
	require.True(t, e.quiet, "検査用の値は、サーバーのログを抑えた接続だけに流す")
	return canaries{bind: prefix + "-bind", raw: prefix + "-raw", failure: prefix + "-failure"}
}

func (c canaries) literalStatement() string { return "SELECT '" + c.raw + "'" }

func (c canaries) explainStatement() string {
	return "EXPLAIN SELECT aggregate_id FROM outbox WHERE aggregate_id = '" + c.raw + "'"
}

func (c canaries) countIn(text string) int {
	total := 0
	for _, value := range []string{c.bind, c.raw, c.failure, strconv.Itoa(auditCanaryNumber)} {
		total += strings.Count(text, value)
	}
	return total
}

func (e *auditEnv) output(t *testing.T, records ...audit.Record) string {
	t.Helper()
	b, err := json.Marshal(records)
	require.NoError(t, err)
	return strings.Join([]string{
		e.tracer.logs(), e.spans.Render(), e.tracer.metrics.Render(t), strings.Join(e.names.snapshot(), "\n"), string(b),
	}, "\n")
}

func sendCanaries(ctx context.Context, t *testing.T, e *auditEnv) string {
	t.Helper()
	c := e.canaries(t, *auditCanary)
	_, err := e.sqlDB.ExecContext(ctx, c.literalStatement())
	require.NoError(t, err)
	_, err = e.sqlDB.ExecContext(ctx, auditIntParam, auditCanaryNumber)
	require.NoError(t, err)
	_, err = e.sqlDB.ExecContext(ctx, auditIntParam, c.failure)
	require.Error(t, err)

	rows, err := e.sqlDB.QueryContext(ctx, c.explainStatement())
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan.WriteString(line)
	}
	require.NoError(t, rows.Err())
	return plan.String()
}

func (e *auditEnv) readBoundValue(ctx context.Context, l logger.Interface, value string) (int64, error) {
	db, err := e.gormTx(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := db.Session(&gorm.Session{Logger: l}).Raw("SELECT ?::text", value).Rows()
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	n := int64(0)
	for rows.Next() {
		n++
	}
	return n, rows.Err()
}

func rejectsShape(spec audit.Spec, r audit.Record, opSeq int) bool {
	unlisted := slices.ContainsFunc(r.Events, func(e audit.Event) bool {
		return e.OpSeq == opSeq && e.Kind == audit.KindCall && e.SQLShape == "<unlisted>"
	})
	return unlisted && slices.Contains(audit.Verify(spec, []audit.Record{r}), audit.Violation{
		Reason: audit.ReasonEventMismatch, CaseID: r.CaseID, SubCaseID: r.SubCaseID, OpSeq: opSeq, Detail: audit.KindCall + ".sqlShape",
	})
}

func auditSecrets(t *testing.T) {
	t.Parallel()
	bare := newObservedEnv(t, "A19", envOptions{quiet: true}, auditObservation{tracer: true})
	values := bare.canaries(t, *auditCanary)
	sendCanaries(context.Background(), t, bare)
	_, err := bare.sqlDB.ExecContext(context.Background(), "SELECT $1::text", values.bind)
	require.NoError(t, err)
	bare.shutdown(t)
	shown := bare.output(t)
	require.Positive(t, values.countIn(shown))
	require.Positive(t, strings.Count(shown, values.raw), "直接書いた値を、対照が見つけられない")
	recordEvidence(t, "A19", map[string]any{
		"shownBind": strings.Count(shown, values.bind), "shownRaw": strings.Count(shown, values.raw),
		"shownFailure": strings.Count(shown, values.failure), "shownNumber": strings.Count(shown, strconv.Itoa(auditCanaryNumber)),
	})

	refused := newAuditEnv(t, "A19", envOptions{quiet: true})
	refusedCtx, refusedSection := refused.section(context.Background(), t, mainSection)
	plan := sendCanaries(refusedCtx, t, refused)
	refused.shutdown(t)
	refusedRecord := refusedSection.Record(decisionNone, nil, nil)

	env := newAuditEnv(t, "A19", envOptions{quiet: true})
	values = env.canaries(t, *auditCanary)
	ctx, sec := env.section(context.Background(), t, mainSection)
	gormLogger := &countingGormLogger{}
	err = env.mgr.Do(ctx, func(ctx context.Context) error {
		n, err := env.readBoundValue(ctx, gormLogger, values.bind)
		if err != nil {
			return err
		}
		sec.SetRowsReturned(n)
		_, err = env.txOf(t, ctx).ExecContext(ctx, auditIntParam, values.failure)
		return err
	})
	require.Error(t, err)
	assert.Positive(t, gormLogger.traces.Load())
	env.shutdown(t)

	leaks := values.countIn(refused.output(t, refusedRecord)) + values.countIn(env.output(t, sec.Record(decisionNone, nil, nil)))
	env.verify(t, sec.Record(decisionOf(err), nil, map[string]any{
		"rawLiteralRejected": rejectsShape(refused.spec, refusedRecord, 1) && rejectsShape(refused.spec, refusedRecord, 4),
		"explainShowsValue":  strings.Contains(plan, values.raw),
		"leaks":              leaks,
	}))
}
