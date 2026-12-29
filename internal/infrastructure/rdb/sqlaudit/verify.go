package sqlaudit

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
)

// 監査が失敗した理由です。
const (
	ReasonEmpty                     = "empty"
	ReasonCaseMissing               = "caseMissing"
	ReasonCaseDuplicated            = "caseDuplicated"
	ReasonCaseUnexpected            = "caseUnexpected"
	ReasonObserverMissing           = "observerMissing"
	ReasonObserverUnexpected        = "observerUnexpected"
	ReasonEventMissing              = "eventMissing"
	ReasonEventDuplicated           = "eventDuplicated"
	ReasonEventUnexpected           = "eventUnexpected"
	ReasonEventMismatch             = "eventMismatch"
	ReasonEventOrder                = "eventOrder"
	ReasonSpanMissing               = "spanMissing"
	ReasonSpanDuplicated            = "spanDuplicated"
	ReasonSpanUnexpected            = "spanUnexpected"
	ReasonSpanMismatch              = "spanMismatch"
	ReasonNoticeMissing             = "noticeMissing"
	ReasonNoticeDuplicated          = "noticeDuplicated"
	ReasonNoticeUnexpected          = "noticeUnexpected"
	ReasonNoticeMismatch            = "noticeMismatch"
	ReasonConnectionErrorMissing    = "connectionErrorMissing"
	ReasonConnectionErrorDuplicated = "connectionErrorDuplicated"
	ReasonConnectionErrorUnexpected = "connectionErrorUnexpected"
	ReasonConnectionErrorMismatch   = "connectionErrorMismatch"
	ReasonDecision                  = "decisionMismatch"
	ReasonRows                      = "rowsMismatch"
	ReasonFacts                     = "factsMismatch"
	ReasonCommit                    = "commitMismatch"
	ReasonVersions                  = "versionsMismatch"
)

const (
	itemEndNotice       = "endNotice"
	itemConnectionError = "connectionError"
	unrecognizedKind    = "unrecognized"
)

const (
	groupEvent group = iota
	groupSpan
	groupNotice
	groupConnection
)

var (
	anyValue = unchecked{}

	printableKinds = map[string]bool{
		KindCall: true, KindPrepare: true, KindResult: true, KindTxBegin: true, KindTxCommit: true, KindTxRollback: true,
		KindReached + ":" + EvidenceStatementLog: true, KindReached + ":" + EvidenceServerError: true,
		KindReached + ":" + EvidenceActivity: true, SpanOp: true, SpanBatchQuery: true,
		itemEndNotice: true, itemConnectionError: true,
	}

	groupReasons = map[group]reasons{
		groupEvent:  {ReasonEventMissing, ReasonEventDuplicated, ReasonEventUnexpected, ReasonEventMismatch},
		groupSpan:   {ReasonSpanMissing, ReasonSpanDuplicated, ReasonSpanUnexpected, ReasonSpanMismatch},
		groupNotice: {ReasonNoticeMissing, ReasonNoticeDuplicated, ReasonNoticeUnexpected, ReasonNoticeMismatch},
		groupConnection: {
			ReasonConnectionErrorMissing, ReasonConnectionErrorDuplicated,
			ReasonConnectionErrorUnexpected, ReasonConnectionErrorMismatch,
		},
	}
)

// Violation は、監査が失敗した理由と場所です。Detail は項目や種類の名前だけで、観測した値を含みません。
type Violation struct {
	Reason    string `json:"reason"`
	CaseID    string `json:"caseId,omitempty"`
	SubCaseID string `json:"subCaseId,omitempty"`
	OpSeq     int    `json:"opSeq,omitempty"`
	BatchSeq  int    `json:"batchSeq,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type group int

type reasons struct{ missing, duplicated, unexpected, mismatch string }

type unchecked struct{}

type itemKey struct {
	group     group
	op, batch int
	kind      string
}

type item struct {
	key      itemKey
	fields   map[string]any
	optional bool
	pair     *itemKey
}

// Verify は、records を spec と照合し、見つけた食い違いをすべて返します。
func Verify(spec Spec, records []Record) []Violation {
	if len(records) == 0 {
		return []Violation{{Reason: ReasonEmpty}}
	}
	byID := map[string][]Record{}
	for _, r := range records {
		id := recordID(r.CaseID, r.SubCaseID)
		byID[id] = append(byID[id], r)
	}
	var found []Violation
	for _, c := range spec.Cases {
		for _, sub := range c.SubCases {
			id := recordID(c.ID, sub.ID)
			switch got := byID[id]; len(got) {
			case 0:
				found = append(found, Violation{Reason: ReasonCaseMissing, CaseID: c.ID, SubCaseID: sub.ID})
			case 1:
				found = append(found, verifyRecord(spec, sub, got[0])...)
			default:
				found = append(found, Violation{Reason: ReasonCaseDuplicated, CaseID: c.ID, SubCaseID: sub.ID})
			}
			delete(byID, id)
		}
	}
	for range byID {
		found = append(found, Violation{Reason: ReasonCaseUnexpected})
	}
	return found
}

func verifyRecord(spec Spec, sub SubCaseSpec, r Record) []Violation {
	var found []Violation
	for _, o := range spec.RequiredObservers {
		if !slices.Contains(r.Observers, o) {
			found = append(found, Violation{Reason: ReasonObserverMissing, Detail: o})
		}
	}
	if slices.ContainsFunc(r.Observers, func(o string) bool { return !slices.Contains(spec.RequiredObservers, o) }) {
		found = append(found, Violation{Reason: ReasonObserverUnexpected})
	}
	differences := compareItems(expectedItems(spec.Shapes, sub), observedItems(r))
	if len(differences) == 0 {
		differences = checkOrder(r.Events)
	}
	found = append(found, differences...)
	if r.Decision != sub.Decision {
		found = append(found, Violation{Reason: ReasonDecision})
	}
	if !maps.Equal(r.Rows, sub.Rows) {
		found = append(found, Violation{Reason: ReasonRows})
	}
	if !sameFacts(r.Facts, sub.Facts) {
		found = append(found, Violation{Reason: ReasonFacts})
	}
	for i := range found {
		found[i].CaseID, found[i].SubCaseID = r.CaseID, r.SubCaseID
	}
	return found
}

func sameFacts(a, b map[string]any) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

func compareItems(expected, observed []item) []Violation {
	byKey := map[itemKey][]item{}
	present := map[itemKey]bool{}
	for _, o := range observed {
		byKey[o.key] = append(byKey[o.key], o)
		present[o.key] = true
	}
	var found []Violation
	for _, e := range expected {
		names := groupReasons[e.key.group]
		got := byKey[e.key]
		switch {
		case len(got) == 0 && (!e.optional || e.pair != nil && present[*e.pair]):
			found = append(found, e.key.violation(names.missing, e.key.kind))
		case len(got) > 1:
			found = append(found, e.key.violation(names.duplicated, e.key.kind))
		case len(got) == 1:
			for _, field := range differingFields(e.fields, got[0].fields) {
				found = append(found, e.key.violation(names.mismatch, e.key.kind+"."+field))
			}
		}
		delete(byKey, e.key)
	}
	for key := range byKey {
		found = append(found, key.violation(groupReasons[key.group].unexpected, printable(key.kind)))
	}
	slices.SortStableFunc(found, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.OpSeq, b.OpSeq), cmp.Compare(a.BatchSeq, b.BatchSeq),
			cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Detail, b.Detail))
	})
	return found
}

func (k itemKey) violation(reason, detail string) Violation {
	return Violation{Reason: reason, OpSeq: k.op, BatchSeq: k.batch, Detail: detail}
}

func printable(kind string) string {
	if printableKinds[kind] {
		return kind
	}
	return unrecognizedKind
}

func differingFields(expected, observed map[string]any) []string {
	var names []string
	for name, want := range expected {
		if want != any(anyValue) && observed[name] != want {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func checkOrder(events []Event) []Violation {
	var found []Violation
	seen := map[int]bool{}
	called, finished := map[position]int{}, map[position]int{}
	for _, e := range events {
		if seen[e.EventSeq] {
			found = append(found, Violation{Reason: ReasonEventOrder, OpSeq: e.OpSeq, BatchSeq: e.BatchSeq, Detail: "eventSeq"})
		}
		seen[e.EventSeq] = true
		switch e.Kind {
		case KindCall:
			called[position{e.OpSeq, e.BatchSeq}] = e.EventSeq
		case KindResult:
			finished[position{e.OpSeq, e.BatchSeq}] = e.EventSeq
		}
	}
	for _, e := range events {
		at := position{e.OpSeq, e.BatchSeq}
		call, hasCall := called[at]
		result, hasResult := finished[at]
		early := hasCall && e.Kind != KindCall && e.EventSeq < call
		late := hasResult && (e.Kind == KindReached || e.Kind == KindPrepare) && e.EventSeq > result
		if early || late {
			found = append(found, Violation{Reason: ReasonEventOrder, OpSeq: e.OpSeq, BatchSeq: e.BatchSeq, Detail: printable(kindOf(e))})
		}
	}
	return found
}

func observedItems(r Record) []item {
	items := make([]item, 0, len(r.Events)+len(r.Spans)+len(r.EndNotices)+len(r.ConnectionErrors))
	for _, e := range r.Events {
		it := eventItem(e)
		it.fields["owner"] = e.CaseID == r.CaseID && e.SubCaseID == r.SubCaseID
		items = append(items, it)
	}
	for _, s := range r.Spans {
		items = append(items, spanItem(s))
	}
	for _, n := range r.EndNotices {
		items = append(items, item{
			key: itemKey{group: groupNotice, op: n.OpSeq, kind: itemEndNotice}, fields: map[string]any{"count": n.Count},
		})
	}
	for _, c := range r.ConnectionErrors {
		items = append(items, connectionItem(c))
	}
	return items
}

func connectionItem(c ConnectionError) item {
	return item{
		key:    itemKey{group: groupConnection, op: c.OpSeq, kind: itemConnectionError},
		fields: map[string]any{"sqlState": c.SQLState, "severity": c.Severity},
	}
}

func kindOf(e Event) string {
	if e.Kind == KindReached {
		return e.Kind + ":" + e.Evidence
	}
	return e.Kind
}

func eventItem(e Event) item {
	return item{key: itemKey{groupEvent, e.OpSeq, e.BatchSeq, kindOf(e)}, fields: map[string]any{
		"kind": e.Kind, "attempt": e.Attempt, "txSeq": e.TxSeq, "connSeq": e.ConnSeq, "sqlShape": e.SQLShape, "bindCount": e.BindCount,
		"queryName":    e.QueryName,
		"rowsAffected": countText(e.RowsAffected), "rowsReturned": countText(e.RowsReturned),
		"businessCount": countText(e.BusinessCount), "sqlState": e.SQLState, "outcome": e.Outcome,
		"evidence": e.Evidence,
	}}
}

func countText(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func spanItem(s Span) item {
	return item{
		key:    itemKey{groupSpan, s.OpSeq, s.BatchSeq, s.Kind},
		fields: map[string]any{"parent": s.Parent, "parentName": s.ParentName, "ended": s.Ended},
	}
}
