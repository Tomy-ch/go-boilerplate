package live_test

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/sqlaudit"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	auditPassed      = "passed"
	auditNotObserved = "notObserved"
)

var spanName = regexp.MustCompile(`(?m)^\S+ "([^"\\]*)`)

type auditCondition struct {
	name        string
	observation auditObservation
	parent      func(context.Context, *auditEnv) (context.Context, func())
	stop        func(*testing.T, *auditEnv)
	stopAt      int
}

type auditScenario struct {
	id  string
	run func(context.Context, *testing.T, *auditEnv, string, int) error
}

type businessResult struct {
	Decision string
	Class    string
	Attempts int
	Outbox   int
	Keys     int
}

func TestSQLAuditCondition(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A20 観測の 7 つの条件で業務の結果は同じになり、欠けた観測は監査が理由つきで落とす", auditConditions)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実際の記録を 1 か所だけ崩すと、監査がその理由と場所を示す", auditBrokenRecords)
		t.Run("操作の span が別の span の下に付くと、監査が親の違いを示す", auditWrongParent)
	})
}

func startRequest(ctx context.Context, e *auditEnv) (context.Context, func()) {
	return e.spans.StartSpan(ctx, "request")
}

func stopProvider(t *testing.T, e *auditEnv) {
	t.Helper()
	require.NoError(t, e.spans.TracerProvider().Shutdown(context.Background()))
}

func (e *auditEnv) databaseSpans() int {
	total := 0
	for _, m := range spanName.FindAllStringSubmatch(e.spans.Render(), -1) {
		if m[1] != "request" && m[1] != "wiring" {
			total++
		}
	}
	return total
}

func auditConditionList() []auditCondition {
	all := auditObservation{tracer: true, collector: true}
	return []auditCondition{
		{name: "all", observation: all, parent: startRequest},
		{name: "parentNotSampled", observation: all, parent: func(ctx context.Context, _ *auditEnv) (context.Context, func()) {
			return testkit.WithUnsampledSpan(ctx), func() {}
		}},
		{name: "noParent", observation: all, parent: func(ctx context.Context, _ *auditEnv) (context.Context, func()) {
			return ctx, func() {}
		}},
		{name: "productionOff", observation: auditObservation{tracer: true}, parent: startRequest, stop: stopProvider},
		{name: "noTracer", parent: startRequest},
		{name: "collectorStopped", observation: all, parent: startRequest, stopAt: 1, stop: func(_ *testing.T, e *auditEnv) {
			e.collector.Stop()
		}},
		{name: "providerStopped", observation: all, parent: startRequest, stopAt: 1, stop: stopProvider},
	}
}

func auditScenarios() []auditScenario {
	return []auditScenario{
		{"success", func(ctx context.Context, _ *testing.T, env *auditEnv, key string, _ int) error {
			return env.insertOutboxInTx(ctx, key)
		}},
		{"retry", func(ctx context.Context, t *testing.T, env *auditEnv, key string, attempt int) error {
			t.Helper()
			if err := env.insertOutboxInTx(ctx, key); err != nil {
				return err
			}
			if attempt == 1 {
				return raise(ctx, env.txOf(t, ctx), "40001")
			}
			return nil
		}},
		{"constraint", func(ctx context.Context, t *testing.T, env *auditEnv, key string, _ int) error {
			t.Helper()
			if err := insertIdempotencyKey(ctx, env.txOf(t, ctx), key); err != nil {
				return err
			}
			return insertIdempotencyKey(ctx, env.txOf(t, ctx), key)
		}},
	}
}

func classOf(err error) string {
	for name, class := range map[string]error{
		"conflict": apperror.ErrConflict, "unavailable": apperror.ErrUnavailable, "internal": apperror.ErrInternal,
	} {
		if xerrors.Is(err, class) {
			return name
		}
	}
	if err != nil {
		return "other"
	}
	return ""
}

func scenarioRows(id string, result businessResult) map[string]int {
	if id == "constraint" {
		return map[string]int{"idempotencyKeys": result.Keys}
	}
	return map[string]int{"outbox": result.Outbox}
}

func runCondition(t *testing.T, condition auditCondition) (*auditEnv, []businessResult, []sqlaudit.Record, int) {
	t.Helper()
	env := newObservedEnv(t, "A20", envOptions{}, condition.observation)
	scenarios := auditScenarios()
	results := make([]businessResult, 0, len(scenarios))
	sections := make([]*sqlaudit.Section, 0, len(scenarios))
	spansAtStop := 0

	for i, scenario := range scenarios {
		if i == condition.stopAt && condition.stop != nil {
			condition.stop(t, env)
			spansAtStop = env.databaseSpans()
		}
		key := uniqueKey(t)
		parentCtx, end := condition.parent(context.Background(), env)
		ctx, sec := env.collector.WithCase(parentCtx, env.caseID, scenario.id)
		waited, attempt := env.sleeper.waits.Load(), 0
		err := env.mgr.Do(ctx, func(ctx context.Context) error {
			attempt++
			return scenario.run(ctx, t, env, key, attempt)
		})
		end()
		assert.EqualValues(t, attempt-1, env.sleeper.waits.Load()-waited, "%s/%s: tx を開く前の再試行がある", condition.name, scenario.id)
		if decisionOf(err) == decisionUnknown {
			t.Logf("%s/%s: %v", condition.name, scenario.id, err)
		}
		sections = append(sections, sec)
		results = append(results, businessResult{
			Decision: decisionOf(err), Class: classOf(err), Attempts: attempt,
			Outbox: env.outboxRows(t, key), Keys: env.idempotencyRows(t, key),
		})
	}

	env.shutdown(t)
	records := make([]sqlaudit.Record, 0, len(sections)+1)
	for i, sec := range sections {
		id := scenarios[i].id
		records = append(records, sec.Record(results[i].Decision, scenarioRows(id, results[i]), nil))
	}
	return env, results, records, spansAtStop
}

func auditVerdict(t *testing.T, env *auditEnv, observation auditObservation, everyRun bool, records []sqlaudit.Record) string {
	t.Helper()
	if !observation.collector {
		for _, r := range records {
			assert.Empty(t, r.Events)
			assert.Empty(t, r.Spans)
		}
		return auditNotObserved
	}
	spec := caseSpec(t, env.spec, env.caseID)
	spec.Cases[0].SubCases = slices.DeleteFunc(slices.Clone(spec.Cases[0].SubCases), func(s sqlaudit.SubCaseSpec) bool {
		return s.ID == "comparison"
	})
	violations := sqlaudit.Verify(spec, records)
	reasons := make([]string, 0, len(violations))
	broken := map[string]bool{}
	for _, v := range violations {
		reasons = append(reasons, v.Reason)
		broken[v.SubCaseID] = true
	}
	if !everyRun {
		assert.Equal(t, map[string]bool{"retry": true, "constraint": true}, broken)
	}
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)
	switch {
	case len(reasons) == 0:
		return auditPassed
	case slices.Equal(reasons, []string{sqlaudit.ReasonEventMissing, sqlaudit.ReasonNoticeMissing, sqlaudit.ReasonSpanMissing}):
		return sqlaudit.ReasonEventMissing
	default:
		return strings.Join(reasons, ",")
	}
}

func auditConditions(t *testing.T) {
	t.Parallel()
	verdicts := map[string]any{}
	var complete *auditEnv
	var baseline []businessResult
	var records []sqlaudit.Record
	same := true
	spans, spansAtStop := map[string]int{}, map[string]int{}

	for _, condition := range auditConditionList() {
		env, results, observed, atStop := runCondition(t, condition)
		spans[condition.name], spansAtStop[condition.name] = env.databaseSpans(), atStop
		verdicts[condition.name] = auditVerdict(t, env, condition.observation, condition.stopAt == 0, observed)
		if condition.name == "collectorStopped" {
			assert.Empty(t, slices.Concat(observed[1].Events, observed[2].Events))
		}
		if complete == nil {
			complete, baseline, records = env, results, observed
			continue
		}
		same = same && assert.Equal(t, baseline, results, condition.name)
	}

	assert.Positive(t, spansAtStop["collectorStopped"])
	assert.Equal(t, map[string]int{
		"all": spans["all"], "parentNotSampled": 0, "noParent": 0, "productionOff": 0, "noTracer": 0,
		"collectorStopped": spans["all"], "providerStopped": spansAtStop["providerStopped"],
	}, spans)
	assert.Greater(t, spans["all"], spans["providerStopped"])

	_, comparison := complete.collector.WithCase(context.Background(), complete.caseID, "comparison")
	records = append(records, comparison.Record(decisionNone, nil, map[string]any{"sameBusinessResult": same, "audit": verdicts}))
	complete.verify(t, records...)
}

func businessErrorRecord(t *testing.T, nested bool) (*auditEnv, sqlaudit.Record) {
	t.Helper()
	env := newAuditEnv(t, "A06", envOptions{})
	key := uniqueKey(t)
	errBusiness := xerrors.New("business")
	ctx, sec := env.section(context.Background(), t, mainSection)
	if nested {
		var end func()
		ctx, end = env.spans.StartSpan(ctx, "unrelated")
		t.Cleanup(end)
	}
	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := env.insertOutboxInTx(ctx, key); err != nil {
			return err
		}
		return errBusiness
	})
	require.ErrorIs(t, err, errBusiness)
	env.shutdown(t)
	return env, sec.Record(decisionOf(err), env.outbox(t, key), nil)
}

func auditBrokenRecords(t *testing.T) {
	t.Parallel()
	env, intact := businessErrorRecord(t, false)
	require.Empty(t, sqlaudit.Verify(env.spec, []sqlaudit.Record{intact}))
	resultOf := func(op int) func(sqlaudit.Event) bool {
		return func(e sqlaudit.Event) bool { return e.OpSeq == op && e.Kind == sqlaudit.KindResult }
	}
	at := func(reason string, op int, detail string) sqlaudit.Violation {
		return sqlaudit.Violation{Reason: reason, CaseID: "A06", SubCaseID: mainSection, OpSeq: op, Detail: detail}
	}

	for name, tc := range map[string]struct {
		edit func(*sqlaudit.Record)
		want []sqlaudit.Violation
	}{
		"結果を 1 件落とす": {func(r *sqlaudit.Record) {
			r.Events = slices.DeleteFunc(r.Events, resultOf(2))
		}, []sqlaudit.Violation{at(sqlaudit.ReasonEventMissing, 2, sqlaudit.KindResult)}},
		"1 件を落とし、別の 1 件を重ねる": {func(r *sqlaudit.Record) {
			again := r.Events[slices.IndexFunc(r.Events, resultOf(3))]
			r.Events = slices.DeleteFunc(r.Events, resultOf(2))
			again.EventSeq = len(r.Events) + 10
			r.Events = append(r.Events, again)
		}, []sqlaudit.Violation{at(sqlaudit.ReasonEventMissing, 2, sqlaudit.KindResult), at(sqlaudit.ReasonEventDuplicated, 3, sqlaudit.KindResult)}},
		"成功を不明に書き換える": {func(r *sqlaudit.Record) {
			r.Events[slices.IndexFunc(r.Events, resultOf(2))].Outcome = sqlaudit.OutcomeUnknown
		}, []sqlaudit.Violation{at(sqlaudit.ReasonEventMismatch, 2, sqlaudit.KindResult+".outcome")}},
		"span を 1 件落とす": {func(r *sqlaudit.Record) {
			r.Spans = slices.DeleteFunc(r.Spans, func(s sqlaudit.Span) bool { return s.OpSeq == 2 && s.Kind == sqlaudit.SpanOp })
		}, []sqlaudit.Violation{at(sqlaudit.ReasonSpanMissing, 2, sqlaudit.SpanOp)}},
		"必須の観測器を外す": {func(r *sqlaudit.Record) {
			r.Observers = slices.DeleteFunc(r.Observers, func(o string) bool { return o == "statementLog" })
		}, []sqlaudit.Violation{at(sqlaudit.ReasonObserverMissing, 0, "statementLog")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			broken := intact
			broken.Events, broken.Spans, broken.Observers = slices.Clone(intact.Events), slices.Clone(intact.Spans), slices.Clone(intact.Observers)
			tc.edit(&broken)
			assert.Equal(t, tc.want, sqlaudit.Verify(env.spec, []sqlaudit.Record{broken}))
		})
	}
}

func auditWrongParent(t *testing.T) {
	t.Parallel()
	env, observed := businessErrorRecord(t, true)
	violations := sqlaudit.Verify(env.spec, []sqlaudit.Record{observed})
	require.Len(t, violations, 3)
	for i, v := range violations {
		assert.Equal(t, sqlaudit.Violation{
			Reason: sqlaudit.ReasonSpanMismatch, CaseID: "A06", SubCaseID: mainSection, OpSeq: i + 1, Detail: sqlaudit.SpanOp + ".parent",
		}, v)
	}
}
