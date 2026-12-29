package sqlaudit

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// Verified は、監査を通った記録のうち、公開する項目です。照合した期待値のファイルの SHA-256 と、走らせたコードを添えます。
// SQL の本文は持たず、期待値が照合を省いた項目は空にします。
type Verified struct {
	ExpectationsSHA256 string            `json:"expectationsSha256"`
	Source             Source            `json:"source"`
	FixedVersions      map[string]string `json:"fixedVersions"`
	LibraryFacts       []VerifiedFact    `json:"libraryFacts"`
	Records            []VerifiedRecord  `json:"records"`
}

// VerifiedFact は、LibraryFact のうち公開する項目です。
type VerifiedFact struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

// VerifiedRecord は、監査を通った 1 つの区間の記録と件数です。Facts は、数と真偽だけです。
type VerifiedRecord struct {
	CaseID           string            `json:"caseId"`
	SubCaseID        string            `json:"subCaseId"`
	Decision         string            `json:"decision"`
	Rows             map[string]int    `json:"rows,omitempty"`
	Facts            map[string]any    `json:"facts,omitempty"`
	Events           []VerifiedEvent   `json:"events"`
	Spans            []Span            `json:"spans"`
	EndNotices       []EndNotice       `json:"endNotices"`
	ConnectionErrors []ConnectionError `json:"connectionErrors,omitempty"`
	Counts           Counts            `json:"counts"`
}

// VerifiedEvent は、Event のうち公開する項目です。起きた順に並びます。Shape は、SQL の本文の代わりに、期待値に登録した名前です。
type VerifiedEvent struct {
	Attempt       int    `json:"attempt"`
	TxSeq         int    `json:"txSeq,omitempty"`
	ConnSeq       int    `json:"connSeq,omitempty"`
	OpSeq         int    `json:"opSeq"`
	BatchSeq      int    `json:"batchSeq,omitempty"`
	Kind          string `json:"kind"`
	Shape         string `json:"shape,omitempty"`
	QueryName     string `json:"queryName,omitempty"`
	BindCount     int    `json:"bindCount,omitempty"`
	RowsAffected  *int64 `json:"rowsAffected,omitempty"`
	RowsReturned  *int64 `json:"rowsReturned,omitempty"`
	BusinessCount *int64 `json:"businessCount,omitempty"`
	SQLState      string `json:"sqlState,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	Evidence      string `json:"evidence,omitempty"`
}

func newVerified(spec Spec, expectations []byte, source Source, records []Record) Verified {
	sum := sha256.Sum256(expectations)
	v := Verified{
		ExpectationsSHA256: hex.EncodeToString(sum[:]), Source: source, FixedVersions: spec.FixedVersions,
		LibraryFacts: make([]VerifiedFact, 0, len(spec.LibraryFacts)),
		Records:      make([]VerifiedRecord, 0, len(records)),
	}
	for _, f := range spec.LibraryFacts {
		v.LibraryFacts = append(v.LibraryFacts, VerifiedFact{ID: f.ID, Version: f.Version, Status: f.Status})
	}
	subs := map[string]SubCaseSpec{}
	for _, c := range spec.Cases {
		for _, sub := range c.SubCases {
			subs[recordID(c.ID, sub.ID)] = sub
		}
	}
	for _, r := range records {
		v.Records = append(v.Records, newVerifiedRecord(subs[recordID(r.CaseID, r.SubCaseID)], r))
	}
	return v
}

func newVerifiedRecord(sub SubCaseSpec, r Record) VerifiedRecord {
	ops := map[int]OpSpec{}
	for _, op := range sub.Ops {
		ops[op.OpSeq] = op
	}
	v := VerifiedRecord{
		CaseID: r.CaseID, SubCaseID: r.SubCaseID, Decision: r.Decision, Rows: r.Rows, Facts: map[string]any{},
		EndNotices: r.EndNotices, ConnectionErrors: r.ConnectionErrors, Counts: CountOf(r.Events),
		Events: make([]VerifiedEvent, 0, len(r.Events)), Spans: make([]Span, 0, len(r.Spans)),
	}
	for name, fact := range r.Facts {
		switch fact.(type) {
		case float64, bool:
			v.Facts[name] = fact
		}
	}
	events := slices.SortedStableFunc(slices.Values(r.Events), func(a, b Event) int { return cmp.Compare(a.EventSeq, b.EventSeq) })
	for _, e := range events {
		v.Events = append(v.Events, newVerifiedEvent(ops[e.OpSeq], e))
	}
	for _, s := range r.Spans {
		if s.Kind == SpanOp {
			s.ParentName = ops[s.OpSeq].ParentName
		}
		v.Spans = append(v.Spans, s)
	}
	return v
}

func newVerifiedEvent(op OpSpec, e Event) VerifiedEvent {
	v := VerifiedEvent{
		Attempt: e.Attempt, TxSeq: e.TxSeq, ConnSeq: op.ConnSeq, OpSeq: e.OpSeq, BatchSeq: e.BatchSeq,
		Kind: e.Kind, BindCount: e.BindCount, RowsAffected: e.RowsAffected, RowsReturned: e.RowsReturned,
		BusinessCount: e.BusinessCount, SQLState: e.SQLState, Outcome: e.Outcome, Evidence: e.Evidence,
	}
	statement := op.StatementSpec
	for _, b := range op.Batch {
		if b.BatchSeq == e.BatchSeq {
			statement = b.StatementSpec
		}
	}
	switch e.Kind {
	case KindCall:
		v.Shape, v.QueryName = statement.Shape, statement.QueryName
	case KindPrepare:
		v.Shape = cmp.Or(op.PrepareShape, op.Shape)
	}
	return v
}
