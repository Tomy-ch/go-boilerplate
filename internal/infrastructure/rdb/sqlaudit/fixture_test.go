package sqlaudit

import (
	_ "embed"
	"slices"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/require"
)

//go:embed testdata/fixture.json
var fixtureSpec string

func loadFixture(t *testing.T) Spec {
	t.Helper()
	spec, err := LoadSpec([]byte(fixtureSpec))
	require.NoError(t, err)
	return spec
}

func loadExpectations(t *testing.T) Spec {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile("testdata/audit_expectations.json")
	require.NoError(t, err)
	spec, err := LoadSpec(b)
	require.NoError(t, err)
	return spec
}

func own(caseID, subCaseID string, events []Event) []Event {
	for i := range events {
		events[i].CaseID, events[i].SubCaseID, events[i].EventSeq = caseID, subCaseID, i+1
	}
	return events
}

func fixtureVersions() map[string]string { return map[string]string{"go": "1.0"} }

func allObservers() []string { return []string{"driverTracer", "statementLog", "spanRecorder"} }

func txRecord() Record {
	at := func(op int, e Event) Event {
		e.Attempt, e.TxSeq, e.ConnSeq, e.OpSeq = 1, 1, 1, op
		return e
	}
	return Record{
		Commit: fixtureCommit, Versions: fixtureVersions(), CaseID: "T1", SubCaseID: "main", Observers: allObservers(),
		Decision: "committed", Rows: map[string]int{"t": 2},
		Events: own("T1", "main", []Event{
			at(1, Event{Kind: KindCall, SQLShape: "begin"}),
			at(1, Event{Kind: KindReached, Evidence: EvidenceStatementLog}),
			at(1, Event{Kind: KindResult, Outcome: OutcomeOK}),
			at(1, Event{Kind: KindTxBegin}),
			at(2, Event{Kind: KindCall, SQLShape: "INSERT INTO t VALUES ($1)", BindCount: 1}),
			at(2, Event{Kind: KindPrepare, SQLShape: "INSERT INTO t VALUES ($1)", Outcome: OutcomeOK}),
			at(2, Event{Kind: KindReached, Evidence: EvidenceStatementLog}),
			at(2, Event{Kind: KindResult, Outcome: OutcomeOK, RowsAffected: new(int64(1))}),
			at(3, Event{Kind: KindCall, SQLShape: "INSERT INTO t VALUES ($1)", BindCount: 1}),
			at(3, Event{Kind: KindReached, Evidence: EvidenceStatementLog}),
			at(3, Event{Kind: KindResult, Outcome: OutcomeOK, RowsAffected: new(int64(1))}),
			at(4, Event{Kind: KindCall, SQLShape: "commit"}),
			at(4, Event{Kind: KindResult, Outcome: OutcomeUnknown}),
		}),
		Spans: []Span{
			{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true},
			{OpSeq: 2, Kind: SpanOp, Parent: ParentRequest, Ended: true},
			{OpSeq: 2, Kind: SpanPrepare, Parent: ParentOp, Ended: true},
			{OpSeq: 3, Kind: SpanOp, Parent: ParentRequest, Ended: true},
			{OpSeq: 4, Kind: SpanOp, Parent: ParentRequest, Ended: true},
		},
		EndNotices:       []EndNotice{{OpSeq: 1, Count: 1}, {OpSeq: 2, Count: 1}, {OpSeq: 3, Count: 1}, {OpSeq: 4, Count: 1}},
		ConnectionErrors: []ConnectionError{{OpSeq: 4, SQLState: "57P01", Severity: "FATAL"}},
	}
}

func batchRecord() Record {
	at := func(batch int, e Event) Event {
		e.Attempt, e.ConnSeq, e.OpSeq, e.BatchSeq = 1, 1, 1, batch
		return e
	}
	return Record{
		Commit: fixtureCommit, Versions: fixtureVersions(), CaseID: "T2", SubCaseID: "ok", Observers: allObservers(), Decision: "none",
		Facts: map[string]any{"statementsWhileClosing": float64(0)},
		Events: own("T2", "ok", []Event{
			at(0, Event{Kind: KindCall}),
			at(1, Event{Kind: KindCall, SQLShape: "SELECT $1::text", BindCount: 1}),
			at(2, Event{Kind: KindCall, SQLShape: "SELECT $1::text", BindCount: 1}),
			at(1, Event{Kind: KindReached, Evidence: EvidenceStatementLog}),
			at(1, Event{Kind: KindResult, Outcome: OutcomeOK}),
			at(2, Event{Kind: KindReached, Evidence: EvidenceStatementLog}),
			at(2, Event{Kind: KindResult, Outcome: OutcomeOK}),
			at(0, Event{Kind: KindResult, Outcome: OutcomeOK}),
		}),
		Spans: []Span{
			{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true},
			{OpSeq: 1, BatchSeq: 1, Kind: SpanBatchQuery, Parent: ParentOp, Ended: true},
			{OpSeq: 1, BatchSeq: 2, Kind: SpanBatchQuery, Parent: ParentOp, Ended: true},
		},
		EndNotices: []EndNotice{{OpSeq: 1, Count: 1}},
	}
}

func rejectedBatchRecord() Record {
	return Record{
		Commit: fixtureCommit, Versions: fixtureVersions(), CaseID: "T2", SubCaseID: "prepareFailed", Observers: allObservers(), Decision: "none",
		Events: own("T2", "prepareFailed", []Event{
			{Attempt: 1, ConnSeq: 1, OpSeq: 1, Kind: KindCall},
			{Attempt: 1, ConnSeq: 1, OpSeq: 1, BatchSeq: 1, Kind: KindCall, SQLShape: "SELEC $1", BindCount: 1},
			{Attempt: 1, ConnSeq: 1, OpSeq: 1, Kind: KindReached, Evidence: EvidenceServerError},
			{Attempt: 1, ConnSeq: 1, OpSeq: 1, BatchSeq: 1, Kind: KindResult, Outcome: OutcomeNotExecuted},
			{Attempt: 1, ConnSeq: 1, OpSeq: 1, Kind: KindResult, Outcome: OutcomeError, SQLState: "42601"},
		}),
		Spans:      []Span{{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true}},
		EndNotices: []EndNotice{{OpSeq: 1, Count: 2}},
	}
}

func canceledRecord() Record {
	return Record{
		Commit: fixtureCommit, Versions: fixtureVersions(), CaseID: "T3", SubCaseID: "main", Observers: allObservers(), Decision: "failed",
		Events: own("T3", "main", []Event{
			{Attempt: 1, ConnSeq: 7, OpSeq: 1, Kind: KindCall, SQLShape: "SELECT $1::text", BindCount: 1},
			{Attempt: 1, ConnSeq: 7, OpSeq: 1, Kind: KindReached, Evidence: EvidenceActivity},
			{Attempt: 1, ConnSeq: 7, OpSeq: 1, Kind: KindResult, Outcome: OutcomeUnknown},
		}),
		Spans:      []Span{{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true}},
		EndNotices: []EndNotice{{OpSeq: 1, Count: 1}},
	}
}

func productRecord() Record {
	return Record{
		Commit: fixtureCommit, Versions: fixtureVersions(), CaseID: "T4", SubCaseID: "main", Observers: allObservers(), Decision: "failed",
		Events: own("T4", "main", []Event{
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 1, Kind: KindCall, SQLShape: "begin", QueryName: "unknown"},
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 1, Kind: KindReached, Evidence: EvidenceStatementLog},
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 1, Kind: KindResult, Outcome: OutcomeOK},
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 2, Kind: KindCall, SQLShape: "SELECT $1::text", BindCount: 1, QueryName: "thing.read"},
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 2, Kind: KindReached, Evidence: EvidenceStatementLog},
			{Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 2, Kind: KindResult, Outcome: OutcomeOK},
		}),
		Spans: []Span{
			{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, ParentName: ParentRequest, Ended: true},
			{OpSeq: 2, Kind: SpanOp, Parent: ParentInRequest, ParentName: "infrastructure.thing.Read", Ended: true},
		},
		EndNotices: []EndNotice{{OpSeq: 1, Count: 1}, {OpSeq: 2, Count: 1}},
	}
}

func allRecords() []Record {
	return []Record{txRecord(), batchRecord(), rejectedBatchRecord(), canceledRecord(), productRecord()}
}

func eventAt(t *testing.T, r Record, op, batch int, kind string) int {
	t.Helper()
	i := slices.IndexFunc(r.Events, func(e Event) bool { return e.OpSeq == op && e.BatchSeq == batch && e.Kind == kind })
	require.GreaterOrEqual(t, i, 0)
	return i
}

func dropEvent(t *testing.T, r *Record, op, batch int, kind string) {
	t.Helper()
	i := eventAt(t, *r, op, batch, kind)
	r.Events = slices.Delete(r.Events, i, i+1)
}

func repeatEvent(t *testing.T, r *Record, op, batch int) {
	t.Helper()
	e := r.Events[eventAt(t, *r, op, batch, KindReached)]
	e.EventSeq = len(r.Events) + 100
	r.Events = append(r.Events, e)
}
