package live_test

import (
	"context"
	"encoding/json"
	"flag"
	"maps"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/sqlaudit"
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
	auditExpectations = "../testdata/audit_expectations.json"
	mainSection       = "main"
	observerKinds     = 3

	decisionCommitted         = "committed"
	decisionFailed            = "failed"
	decisionUnknown           = "unknown"
	decisionRollbackConfirmed = "rollbackConfirmed"
	decisionNone              = "none"
)

var (
	auditRecordsDir = flag.String("sqlaudit.records-dir", "", "directory to write SQL audit records into")
	auditCommit     = flag.String("sqlaudit.commit", "", "commit the SQL audit runs on, written into every record")
)

type auditObservation struct{ tracer, collector bool }

type queryTelemetry struct {
	subCaseID  string
	opSeq      int
	queryName  string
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
	sqlaudit.DriverTracer

	spans   *testkit.SpanRecorder
	metrics *testkit.MetricRecorder
	logs    func() string
}

type auditEnv struct {
	*liveEnv

	caseID    string
	spec      sqlaudit.Spec
	collector *sqlaudit.Collector
	spans     *testkit.SpanRecorder
	names     *queryNames
	tracer    productionTracer
}

func (q *queryNames) Observe(ctx context.Context, attrs driver.QueryAttrs) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.names = append(q.names, attrs.QueryName)
	if subCaseID, opSeq, ok := sqlaudit.OperationOf(ctx); ok {
		q.operations = append(q.operations, queryTelemetry{
			subCaseID: subCaseID, opSeq: opSeq, queryName: attrs.QueryName, spanID: observability.SpanIDFromContext(ctx),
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

func lineageOf(spans *testkit.SpanRecorder) func(context.Context, string) (string, bool) {
	return func(ctx context.Context, rootID string) (string, bool) {
		label := spans.Relabel(observability.SpanIDFromContext(ctx))
		parent := label[:max(strings.LastIndex(label, "."), 0)]
		for line := range strings.Lines(spans.Render()) {
			rest, found := strings.CutPrefix(line, parent+` "`)
			if name, _, quoted := strings.Cut(rest, `" kind=`); parent != "" && found && quoted {
				return name, strings.HasPrefix(label, spans.Relabel(rootID)+".")
			}
		}
		return "", false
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
	).(sqlaudit.DriverTracer)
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
	spec, err := sqlaudit.LoadSpec(b)
	require.NoError(t, err)

	var attached []string
	names := &queryNames{}
	inner := newProductionTracer(t, names)
	spans := inner.spans
	collector := sqlaudit.NewCollector(inner, sqlaudit.Options{
		Probe: sqlaudit.SpanProbe{
			ID:           observability.SpanIDFromContext,
			Parent:       testkit.ParentSpanIDOf,
			Recording:    func(ctx context.Context) bool { return testkit.SpanStateOf(ctx).Recording },
			BatchQueries: batchQueriesOf(spans),
			Lineage:      lineageOf(spans),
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
	}
	env := newLiveEnv(t, opts)
	attached = attachedObservers(collector.Health(), spans)
	return &auditEnv{
		liveEnv: env, caseID: caseID, spec: caseSpec(t, spec, caseID), collector: collector,
		spans: spans, names: names, tracer: inner,
	}
}

func attachedObservers(health sqlaudit.Health, spans *testkit.SpanRecorder) []string {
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

func caseSpec(t *testing.T, spec sqlaudit.Spec, caseID string) sqlaudit.Spec {
	t.Helper()
	spec.Cases = slices.DeleteFunc(slices.Clone(spec.Cases), func(c sqlaudit.CaseSpec) bool { return c.ID != caseID })
	require.Len(t, spec.Cases, 1)
	return spec
}

func (e *auditEnv) section(ctx context.Context, t *testing.T, subCaseID string) (context.Context, *sqlaudit.Section) {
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

func (e *auditEnv) requireTelemetry(t *testing.T, r sqlaudit.Record) {
	t.Helper()
	messages := e.logMessages(t)
	outcomes := map[int]sqlaudit.Event{}
	for _, event := range r.Events {
		if event.Kind == sqlaudit.KindResult && event.BatchSeq == 0 {
			outcomes[event.OpSeq] = event
		}
	}
	for _, event := range r.Events {
		if event.Kind != sqlaudit.KindCall || event.BatchSeq != 0 || event.SQLShape == "" || strings.HasPrefix(event.SQLShape, "copy ") {
			continue
		}
		at := r.CaseID + "/" + r.SubCaseID + " op=" + strconv.Itoa(event.OpSeq)
		seen := e.names.of(r.SubCaseID, event.OpSeq)
		notices := len(seen)
		require.Equal(t, 1, notices, at)
		result, status, allowed := outcomes[event.OpSeq], "error", []string{"DB query failed"}
		if result.Outcome == sqlaudit.OutcomeOK {
			status, allowed = "success", []string{"DB query completed", "DB slow query"}
		}
		assert.Equal(t, status, seen[0].status, at)
		if result.Outcome != sqlaudit.OutcomeUnknown && result.Outcome != sqlaudit.OutcomeNotSent {
			assert.Equal(t, errorClassOf(result.SQLState), seen[0].errorClass, at)
		}
		if logged := messages[seen[0].spanID]; assert.Len(t, logged, 1, at) {
			assert.Contains(t, allowed, logged[0], at)
		}
	}
}

func (e *auditEnv) complete(t *testing.T, records []sqlaudit.Record) {
	t.Helper()
	versions := e.versions(t)
	for i := range records {
		records[i].Versions = versions
		for j := range records[i].Events {
			event := &records[i].Events[j]
			if seen := e.names.of(event.SubCaseID, event.OpSeq); event.Kind == sqlaudit.KindCall && event.BatchSeq == 0 && len(seen) == 1 {
				event.QueryName = seen[0].queryName
			}
		}
	}
}

func (e *auditEnv) versions(t *testing.T) map[string]string {
	t.Helper()
	info, ok := debug.ReadBuildInfo()
	require.True(t, ok)
	modules := map[string]string{
		"github.com/jackc/pgx/v5": "pgx", "github.com/exaring/otelpgx": "otelpgx", "gorm.io/gorm": "gorm", "gorm.io/gen": "gen",
	}
	var server string
	require.NoError(t, e.admin.QueryRow(context.Background(), "SELECT split_part(current_setting('server_version'), ' ', 1)").Scan(&server))
	versions := map[string]string{"go": strings.TrimPrefix(info.GoVersion, "go"), "postgresql": server}
	for _, dep := range info.Deps {
		if name, ok := modules[dep.Path]; ok {
			replaced := dep.Replace != nil
			require.False(t, replaced, name)
			versions[name] = dep.Version
		}
	}
	return versions
}

func (e *auditEnv) verify(t *testing.T, records ...sqlaudit.Record) {
	t.Helper()
	e.complete(t, records)
	assert.Empty(t, sqlaudit.Verify(e.spec, records))
	e.requireHealthy(t)
	for _, r := range records {
		e.requireTelemetry(t, r)
	}

	if *auditRecordsDir == "" {
		return
	}
	for _, r := range records {
		r.Commit = *auditCommit
		require.NoError(t, sqlaudit.Write(pkgfs.OS{}, *auditRecordsDir, r))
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
		" (aggregate_type, aggregate_id, event_type, payload, delivery_channel) VALUES ('sqlaudit', $1, 'sqlaudit.v1', '{}', 'http')", aggregateID)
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
