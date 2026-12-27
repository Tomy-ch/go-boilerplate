package txpoc_test

import (
	"context"
	"flag"
	"maps"
	"slices"
	"strings"
	"sync"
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

type auditObservation struct{ tracer, collector bool }

type queryNames struct {
	mu    sync.Mutex
	names []string
}

type productionTracer struct {
	audit.DriverTracer

	spans   *testkit.SpanRecorder
	metrics *testkit.MetricRecorder
	logs    func() string
}

type auditEnv struct {
	*pocEnv

	caseID    string
	spec      audit.Spec
	collector *audit.Collector
	spans     *testkit.SpanRecorder
	names     *queryNames
	tracer    productionTracer
}

func (q *queryNames) Observe(_ context.Context, attrs driver.QueryAttrs) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.names = append(q.names, attrs.QueryName)
}

func (q *queryNames) snapshot() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.names)
}

func batchQueriesOf(spans *testkit.SpanRecorder) func(context.Context) []bool {
	return func(ctx context.Context) []bool {
		id := observability.SpanIDFromContext(ctx)
		if id == "" {
			return nil
		}
		parent := " parent=" + spans.Relabel(id)
		var ended []bool
		for line := range strings.Lines(spans.Render()) {
			line = strings.TrimSuffix(line, "\n")
			if finished := strings.HasSuffix(line, parent); finished || strings.HasSuffix(line, parent+" unfinished") {
				ended = append(ended, finished)
			}
		}
		return ended
	}
}

func newProductionTracer(t *testing.T, names *queryNames) productionTracer {
	t.Helper()
	spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
	logger, logs := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, time.Now())
	cfg := config.MockConfigForTest(t)
	tracer, ok := driver.NewQueryTracer(
		config.NewDatabaseConfig(cfg), config.NewObservabilityConfig(cfg),
		observability.NewPgxTracer(spans.TracerProvider(), metrics.MeterProvider()), names, logger, logging.NewTestLogFieldBuilder(t),
	).(audit.DriverTracer)
	require.True(t, ok)
	return productionTracer{DriverTracer: tracer, spans: spans, metrics: metrics, logs: logs}
}

func newAuditEnv(t *testing.T, caseID string, opts envOptions) *auditEnv {
	t.Helper()
	return newObservedEnv(t, caseID, opts, auditObservation{tracer: true, collector: true})
}

func newObservedEnv(t *testing.T, caseID string, opts envOptions, observation auditObservation) *auditEnv {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile(auditExpectations)
	require.NoError(t, err)
	spec, err := audit.LoadSpec(b)
	require.NoError(t, err)

	names := &queryNames{}
	inner := newProductionTracer(t, names)
	spans := inner.spans
	collector := audit.NewCollector(inner, audit.Options{
		Probe: audit.SpanProbe{
			ID:           observability.SpanIDFromContext,
			Recording:    func(ctx context.Context) bool { return testkit.SpanStateOf(ctx).Recording },
			BatchQueries: batchQueriesOf(spans),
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
	switch {
	case observation.collector:
		opts.tracer, opts.statementLog = collector, collector.OnNotice
	case observation.tracer:
		opts.tracer = inner
	default:
		opts.untraced = true
	}
	opts.sleeper = audit.AttemptSleeper{Inner: sleeper{}}
	return &auditEnv{
		pocEnv: newPocEnv(t, opts), caseID: caseID, spec: caseSpec(t, spec, caseID), collector: collector,
		spans: spans, names: names, tracer: inner,
	}
}

func caseSpec(t *testing.T, spec audit.Spec, caseID string) audit.Spec {
	t.Helper()
	spec.Cases = slices.DeleteFunc(slices.Clone(spec.Cases), func(c audit.CaseSpec) bool { return c.ID != caseID })
	require.Len(t, spec.Cases, 1)
	return spec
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

func (e *auditEnv) requireHealthy(t *testing.T) {
	t.Helper()
	health := e.collector.Health()
	require.Zero(t, health.Unassigned)
	require.Zero(t, health.UnmatchedNotices)
	require.Zero(t, health.UnlistedShapes)
}

func (e *auditEnv) verify(t *testing.T, records ...audit.Record) {
	t.Helper()
	assert.Empty(t, audit.Verify(e.spec, records))
	e.requireHealthy(t)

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
