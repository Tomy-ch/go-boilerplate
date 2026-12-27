package txpoc_test

import (
	"context"
	"encoding/json"
	"flag"
	"maps"
	"slices"
	"strconv"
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
	observerKinds     = 3

	decisionCommitted         = "committed"
	decisionFailed            = "failed"
	decisionUnknown           = "unknown"
	decisionRollbackConfirmed = "rollbackConfirmed"
	decisionNone              = "none"
)

var auditRecordsDir = flag.String("auditpoc.records-dir", "", "directory to write SQL audit records into")

type auditObservation struct{ tracer, collector bool }

type queryTelemetry struct {
	subCaseID  string
	opSeq      int
	spanID     string
	status     string
	errorClass string
}

type queryNames struct {
	mu         sync.Mutex
	names      []string
	operations []queryTelemetry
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

func TestAuditPoCHarness(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本番の tracer は、指定があり、ほかの tracer も「付けない」の指定も無い接続にだけ付く", func(t *testing.T) {
			t.Parallel()
			own := &mechRecorder{}
			assert.IsType(t, productionTracer{}, defaultTracer(t, envOptions{}, true))
			assert.Nil(t, defaultTracer(t, envOptions{}, false))
			assert.Nil(t, defaultTracer(t, envOptions{untraced: true}, true))
			assert.Same(t, own, defaultTracer(t, envOptions{tracer: own}, true))
		})
	})
}

func (q *queryNames) Observe(ctx context.Context, attrs driver.QueryAttrs) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.names = append(q.names, attrs.QueryName)
	if subCaseID, opSeq, ok := audit.OperationOf(ctx); ok {
		q.operations = append(q.operations, queryTelemetry{
			subCaseID: subCaseID, opSeq: opSeq, spanID: observability.SpanIDFromContext(ctx),
			status: attrs.Status, errorClass: attrs.ErrorClass,
		})
	}
}

func (q *queryNames) of(subCaseID string, opSeq int) []queryTelemetry {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(q.operations), func(o queryTelemetry) bool {
		return o.subCaseID != subCaseID || o.opSeq != opSeq
	})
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

func spanIDs(ctx context.Context) (string, string, bool) {
	traceID, spanID := testkit.SpanIDsOf(ctx)
	return traceID, spanID, true
}

func newProductionTracer(t *testing.T, names *queryNames) productionTracer {
	t.Helper()
	spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
	logger, logs := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), spanIDs, time.Now())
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

	var attached []string
	names := &queryNames{}
	inner := newProductionTracer(t, names)
	spans := inner.spans
	collector := audit.NewCollector(inner, audit.Options{
		Probe: audit.SpanProbe{
			ID:           observability.SpanIDFromContext,
			Parent:       testkit.ParentSpanIDOf,
			Recording:    func(ctx context.Context) bool { return testkit.SpanStateOf(ctx).Recording },
			BatchQueries: batchQueriesOf(spans),
		},
		Shapes: slices.Collect(maps.Values(spec.Shapes)),
		Setup: []string{
			"SELECT current_schemas(false)",
			"SELECT name, setting FROM pg_settings WHERE name LIKE 'log%' OR name = 'client_min_messages'",
		},
		Observers: func() []string { return attached },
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
	env := newPocEnv(t, opts)
	attached = attachedObservers(collector.Health(), spans)
	return &auditEnv{
		pocEnv: env, caseID: caseID, spec: caseSpec(t, spec, caseID), collector: collector,
		spans: spans, names: names, tracer: inner,
	}
}

func attachedObservers(health audit.Health, spans *testkit.SpanRecorder) []string {
	ctx, end := spans.StartSpan(context.Background(), "wiring")
	defer end()
	names := make([]string, 0, observerKinds)
	for name, attached := range map[string]bool{
		"driverTracer": health.Setups > 0, "statementLog": health.SetupNotices > 0, "spanRecorder": testkit.SpanStateOf(ctx).Recording,
	} {
		if attached {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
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
	require.Zero(t, health.BatchMismatch)
}

func (e *auditEnv) logMessages(t *testing.T) map[string][]string {
	t.Helper()
	messages := map[string][]string{}
	for line := range strings.Lines(e.tracer.logs()) {
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		spanID, _ := entry[logging.SpanIDKey].(string)
		message, _ := entry["msg"].(string)
		messages[spanID] = append(messages[spanID], message)
	}
	return messages
}

func (e *auditEnv) requireTelemetry(t *testing.T, r audit.Record) {
	t.Helper()
	messages := e.logMessages(t)
	outcomes := map[int]audit.Event{}
	for _, event := range r.Events {
		if event.Kind == audit.KindResult && event.BatchSeq == 0 {
			outcomes[event.OpSeq] = event
		}
	}
	for _, event := range r.Events {
		if event.Kind != audit.KindCall || event.BatchSeq != 0 || event.SQLShape == "" || strings.HasPrefix(event.SQLShape, "copy ") {
			continue
		}
		at := r.CaseID + "/" + r.SubCaseID + " op=" + strconv.Itoa(event.OpSeq)
		seen := e.names.of(r.SubCaseID, event.OpSeq)
		require.Len(t, seen, 1, at)
		result, status, allowed := outcomes[event.OpSeq], "error", []string{"DB query failed"}
		if result.Outcome == audit.OutcomeOK {
			status, allowed = "success", []string{"DB query completed", "DB slow query"}
		}
		assert.Equal(t, status, seen[0].status, at)
		if result.Outcome != audit.OutcomeUnknown && result.Outcome != audit.OutcomeNotSent {
			assert.Equal(t, errorClassOf(result.SQLState), seen[0].errorClass, at)
		}
		if logged := messages[seen[0].spanID]; assert.Len(t, logged, 1, at) {
			assert.Contains(t, allowed, logged[0], at)
		}
	}
}

func (e *auditEnv) verify(t *testing.T, records ...audit.Record) {
	t.Helper()
	assert.Empty(t, audit.Verify(e.spec, records))
	e.requireHealthy(t)
	for _, r := range records {
		e.requireTelemetry(t, r)
	}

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

func errorClassOf(sqlState string) string {
	switch sqlState {
	case "":
		return ""
	case "23505":
		return "constraint"
	case "40001":
		return "retryable"
	default:
		return "unknown"
	}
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
