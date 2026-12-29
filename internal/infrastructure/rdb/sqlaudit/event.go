// Package sqlaudit は、SQL の実行の記録を、手で固定した期待値と照合します。
package sqlaudit

// イベントの種類です。
const (
	KindCall       = "call"
	KindPrepare    = "prepare"
	KindReached    = "reached"
	KindResult     = "result"
	KindTxBegin    = "txBegin"
	KindTxCommit   = "txCommit"
	KindTxRollback = "txRollback"
)

// 文の結果です。
const (
	OutcomeOK          = "ok"
	OutcomeError       = "error"
	OutcomeNotSent     = "notSent"
	OutcomeNotExecuted = "notExecuted"
	OutcomeUnknown     = "unknown"
)

// DB に届いた証拠の種類です。
const (
	EvidenceStatementLog = "statementLog"
	EvidenceServerError  = "serverError"
	EvidenceActivity     = "activity"
)

// span の種類と、直接の親です。ParentInRequest は、要求の span そのものではなく、その子孫が親であることを示します。
const (
	SpanOp          = "op"
	SpanPrepare     = "prepare"
	SpanBatchQuery  = "batchQuery"
	ParentRequest   = "request"
	ParentInRequest = "inRequest"
	ParentOp        = "op"
	ParentOther     = "other"
)

var txControl = map[string]bool{"begin": true, "commit": true, "rollback": true}

// Event は、1 つの操作について観測した 1 つの事実です。取れなかった件数は nil です。QueryName は、呼び出しにだけ入ります。
type Event struct {
	CaseID        string `json:"caseId"`
	SubCaseID     string `json:"subCaseId"`
	Attempt       int    `json:"attempt"`
	TxSeq         int    `json:"txSeq,omitempty"`
	ConnSeq       int    `json:"connSeq"`
	OpSeq         int    `json:"opSeq"`
	BatchSeq      int    `json:"batchSeq,omitempty"`
	EventSeq      int    `json:"eventSeq"`
	Kind          string `json:"kind"`
	SQLShape      string `json:"sqlShape,omitempty"`
	QueryName     string `json:"queryName,omitempty"`
	BindCount     int    `json:"bindCount,omitempty"`
	RowsAffected  *int64 `json:"rowsAffected,omitempty"`
	RowsReturned  *int64 `json:"rowsReturned,omitempty"`
	BusinessCount *int64 `json:"businessCount,omitempty"`
	SQLState      string `json:"sqlState,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	Evidence      string `json:"evidence,omitempty"`
}

// Span は、操作に対応する span です。ParentName は、操作の直接の親の span の名前です。
type Span struct {
	OpSeq      int    `json:"opSeq"`
	BatchSeq   int    `json:"batchSeq,omitempty"`
	Kind       string `json:"kind"`
	Parent     string `json:"parent"`
	ParentName string `json:"parentName,omitempty"`
	Ended      bool   `json:"ended"`
}

// EndNotice は、ドライバーが 1 つの操作の終わりを通知した回数です。操作の数には使いません。
type EndNotice struct {
	OpSeq int `json:"opSeq"`
	Count int `json:"count"`
}

// ConnectionError は、操作の途中で接続全体を終わらせたエラーです。その文の結果ではないので、Event には入れません。
type ConnectionError struct {
	OpSeq    int    `json:"opSeq"`
	SQLState string `json:"sqlState"`
	Severity string `json:"severity"`
}

// Record は、1 つの区間で観測したものです。Commit と Versions は、記録を書いた試験の commit と、使った物の版です。
type Record struct {
	Commit           string            `json:"commit"`
	Versions         map[string]string `json:"versions"`
	CaseID           string            `json:"caseId"`
	SubCaseID        string            `json:"subCaseId"`
	Observers        []string          `json:"observers"`
	Events           []Event           `json:"events"`
	Spans            []Span            `json:"spans"`
	EndNotices       []EndNotice       `json:"endNotices"`
	ConnectionErrors []ConnectionError `json:"connectionErrors,omitempty"`
	Decision         string            `json:"decision"`
	Rows             map[string]int    `json:"rows,omitempty"`
	Facts            map[string]any    `json:"facts,omitempty"`
}

// Counts は、互いに混ぜない数え方ごとの件数です。Rejected は、サーバーが ERROR を返した操作の数です。
type Counts struct {
	Calls        int `json:"calls"`
	Reached      int `json:"reached"`
	Executed     int `json:"executed"`
	Rejected     int `json:"rejected"`
	Business     int `json:"business"`
	Undetermined int `json:"undetermined"`
}

type position struct{ op, batch int }

type tally struct{ statement, business, reached, executed, rejected, excused bool }

// CountOf は、events を数えます。届いた証拠が無い文は、送っていないか実行していないと分かるものを除いて
// Undetermined に数え、Reached と Executed には入れません。
func CountOf(events []Event) Counts {
	var c Counts
	tallies := map[position]*tally{}
	for _, e := range events {
		at := position{e.OpSeq, e.BatchSeq}
		if tallies[at] == nil {
			tallies[at] = &tally{}
		}
		tallies[at].add(e)
		c.Calls += one(e.Kind == KindCall && e.BatchSeq == 0)
	}
	for _, t := range tallies {
		c.Reached += one(t.reached)
		c.Executed += one(t.executed)
		c.Rejected += one(t.rejected)
		c.Business += one(t.business)
		c.Undetermined += one(t.statement && !t.reached && !t.excused)
	}
	return c
}

func (t *tally) add(e Event) {
	switch e.Kind {
	case KindCall:
		t.statement = e.SQLShape != ""
		t.business = t.statement && !txControl[e.SQLShape]
	case KindReached:
		t.reached = true
		t.executed = t.executed || e.Evidence == EvidenceStatementLog
		t.rejected = t.rejected || e.Evidence == EvidenceServerError
	case KindResult:
		t.excused = e.Outcome == OutcomeNotSent || e.Outcome == OutcomeNotExecuted
	}
}

func one(counted bool) int {
	if counted {
		return 1
	}
	return 0
}
