package txpoc_test

import (
	"context"
	"encoding/json"
	"flag"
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

func newCanaries() canaries {
	return canaries{bind: *auditCanary + "-bind", raw: *auditCanary + "-raw", failure: *auditCanary + "-failure"}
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

func sendCanaries(ctx context.Context, t *testing.T, e *auditEnv, c canaries) string {
	t.Helper()
	_, err := e.sqlDB.ExecContext(ctx, "SELECT '"+c.raw+"'")
	require.NoError(t, err)
	_, err = e.sqlDB.ExecContext(ctx, auditIntParam, auditCanaryNumber)
	require.NoError(t, err)
	_, err = e.sqlDB.ExecContext(ctx, auditIntParam, c.failure)
	require.Error(t, err)

	rows, err := e.sqlDB.QueryContext(ctx, "EXPLAIN SELECT aggregate_id FROM outbox WHERE aggregate_id = '"+c.raw+"'")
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

func readBoundValue(ctx context.Context, l logger.Interface, value string) (int64, error) {
	db, err := gormTx(ctx)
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

func auditSecrets(t *testing.T) {
	t.Parallel()
	values := newCanaries()

	bare := newObservedEnv(t, "A19", envOptions{}, auditObservation{tracer: true})
	sendCanaries(context.Background(), t, bare, values)
	bare.shutdown(t)
	require.Positive(t, values.countIn(bare.output(t)))

	refused := newAuditEnv(t, "A19", envOptions{})
	refusedCtx, refusedSection := refused.section(context.Background(), t, mainSection)
	plan := sendCanaries(refusedCtx, t, refused, values)
	refused.shutdown(t)
	refusedRecord := refusedSection.Record(decisionNone, nil, nil)

	env := newAuditEnv(t, "A19", envOptions{})
	ctx, sec := env.section(context.Background(), t, mainSection)
	gormLogger := &countingGormLogger{}
	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		n, err := readBoundValue(ctx, gormLogger, values.bind)
		if err != nil {
			return err
		}
		sec.SetRowsReturned(n)
		_, err = txOf(t, ctx).ExecContext(ctx, auditIntParam, values.failure)
		return err
	})
	require.Error(t, err)
	assert.Positive(t, gormLogger.traces.Load())
	env.shutdown(t)

	leaks := values.countIn(refused.output(t, refusedRecord)) + values.countIn(env.output(t, sec.Record(decisionNone, nil, nil)))
	env.verify(t, sec.Record(decisionOf(err), nil, map[string]any{
		"rawLiteralRejected": refused.collector.Health().UnlistedShapes >= 2 && len(audit.Verify(refused.spec, []audit.Record{refusedRecord})) > 0,
		"explainShowsValue":  strings.Contains(plan, values.raw),
		"leaks":              leaks,
	}))
}
