package txpoc_test

import (
	"context"
	"flag"
	"maps"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/audit"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	auditExpectations = "testdata/audit_expectations.json"
	mainSection       = "main"

	decisionCommitted         = "committed"
	decisionFailed            = "failed"
	decisionUnknown           = "unknown"
	decisionRollbackConfirmed = "rollbackConfirmed"
	decisionNone              = "none"
)

var auditRecordsDir = flag.String("auditpoc.records-dir", "", "directory to write SQL audit records into")

type auditEnv struct {
	*pocEnv

	caseID    string
	spec      audit.Spec
	collector *audit.Collector
	spans     *testkit.SpanRecorder
}

func newAuditEnv(t *testing.T, caseID string, opts envOptions) *auditEnv {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile(auditExpectations)
	require.NoError(t, err)
	spec, err := audit.LoadSpec(b)
	require.NoError(t, err)

	spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
	logger, _ := logging.NewObservedTestLogger(t)
	cfg := config.MockConfigForTest(t)
	inner, ok := driver.NewQueryTracer(
		config.NewDatabaseConfig(cfg), config.NewObservabilityConfig(cfg),
		observability.NewPgxTracer(spans.TracerProvider(), metrics.MeterProvider()), nil, logger, logging.NewTestLogFieldBuilder(t),
	).(audit.DriverTracer)
	require.True(t, ok)

	collector := audit.NewCollector(inner, audit.Options{
		Probe: audit.SpanProbe{
			ID:        observability.SpanIDFromContext,
			Recording: func(ctx context.Context) bool { return testkit.SpanStateOf(ctx).Recording },
		},
		Shapes: slices.Collect(maps.Values(spec.Shapes)),
		Setup: []string{
			"SELECT current_schemas(false)",
			"SELECT name, setting FROM pg_settings WHERE name LIKE 'log%' OR name = 'client_min_messages'",
		},
		Observers: spec.RequiredObservers,
	})

	if opts.maxConns == 0 {
		opts.maxConns = 1
	}
	opts.tracer, opts.statementLog = collector, collector.OnNotice
	opts.sleeper = audit.AttemptSleeper{Inner: sleeper{}}
	return &auditEnv{pocEnv: newPocEnv(t, opts), caseID: caseID, spec: spec, collector: collector, spans: spans}
}

func (e *auditEnv) section(ctx context.Context, t *testing.T, subCaseID string) (context.Context, *audit.Section) {
	t.Helper()
	ctx, end := e.spans.StartSpan(ctx, "request")
	t.Cleanup(end)
	return e.collector.WithCase(ctx, e.caseID, subCaseID)
}

func (e *auditEnv) shutdown(t *testing.T) {
	t.Helper()
	require.NoError(t, e.sqlDB.Close())
	require.NoError(t, e.measured.Close())
}

func (e *auditEnv) verify(t *testing.T, records ...audit.Record) {
	t.Helper()
	spec := e.spec
	spec.Cases = slices.DeleteFunc(slices.Clone(spec.Cases), func(c audit.CaseSpec) bool { return c.ID != e.caseID })
	require.Len(t, spec.Cases, 1)
	assert.Empty(t, audit.Verify(spec, records))

	health := e.collector.Health()
	assert.Zero(t, health.Unassigned)
	assert.Zero(t, health.UnmatchedNotices)
	assert.Zero(t, health.UnlistedShapes)

	if *auditRecordsDir == "" {
		return
	}
	for _, r := range records {
		require.NoError(t, audit.Write(pkgfs.OS{}, *auditRecordsDir, r))
	}
}

func (e *auditEnv) connectedPID(t *testing.T) int32 {
	t.Helper()
	var pid int32
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT pid FROM pg_stat_activity WHERE application_name = $1", e.schema).Scan(&pid))
	return pid
}

func (e *auditEnv) lockPair(t *testing.T) (int32, int32, bool) {
	t.Helper()
	var waiter, blocker int32
	err := e.admin.QueryRow(context.Background(),
		`SELECT w.pid, b.pid FROM pg_stat_activity w JOIN pg_stat_activity b ON b.pid = ANY (pg_blocking_pids(w.pid))
		 WHERE w.application_name = $1 AND b.application_name = $1 AND w.wait_event_type = 'Lock'`, e.schema).Scan(&waiter, &blocker)
	if xerrors.Is(err, pgx.ErrNoRows) {
		return 0, 0, false
	}
	require.NoError(t, err)
	return waiter, blocker, true
}

func (e *auditEnv) seedOutbox(t *testing.T, aggregateID string) {
	t.Helper()
	_, err := e.admin.Exec(context.Background(), "INSERT INTO "+e.table("outbox")+
		" (aggregate_type, aggregate_id, event_type, payload, delivery_channel) VALUES ('txpoc', $1, 'txpoc.v1', '{}', 'http')", aggregateID)
	require.NoError(t, err)
}

func (e *auditEnv) outbox(t *testing.T, key string) map[string]int {
	t.Helper()
	return map[string]int{"outbox": e.outboxRows(t, key)}
}

func decisionOf(err error) string {
	switch {
	case err == nil:
		return decisionCommitted
	case xerrors.Is(err, apperror.ErrOutcomeUnknown):
		return decisionUnknown
	case xerrors.Is(err, pgx.ErrTxCommitRollback):
		return decisionRollbackConfirmed
	default:
		return decisionFailed
	}
}

func receiveError(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("要求が終わらなかった")
		return nil
	}
}
