package audit

import (
	"context"
	"slices"
	"sync"
	"time"

	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	severityError = "ERROR"
	tagBegin      = "BEGIN"
	tagCommit     = "COMMIT"
	tagRollback   = "ROLLBACK"
)

var _ retry.Sleeper = AttemptSleeper{}

// SpanProbe は、ctx の span を読む口です。ID は span が無ければ空文字を返します。
type SpanProbe struct {
	ID        func(context.Context) string
	Recording func(context.Context) bool
}

// Section は、1 つの要求の区間で観測したものを集めます。並行する要求ごとに分け、ctx に載せて渡します。
type Section struct {
	mu         sync.Mutex
	caseID     string
	subCaseID  string
	observers  []string
	rootSpanID string
	attempt    int
	txCount    int
	txSeq      int
	conns      map[*pgconn.PgConn]int
	ops        []*operation
	events     []*Event
	lost       []ConnectionError
}

// AttemptSleeper は、待機を終えるたびに、ctx の区間の試行番号を 1 進めます。
type AttemptSleeper struct{ Inner retry.Sleeper }

type sectionKey struct{}

type operation struct {
	section  *Section
	base     Event
	wire     string
	span     *tracedSpan
	prepares []*tracedSpan
	result   *Event
	ends     int
}

type tracedSpan struct {
	id        string
	parent    string
	recording func() bool
}

// Sleep は、Inner の待機が最後まで終わったときだけ、試行番号を進めます。
func (s AttemptSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if err := s.Inner.Sleep(ctx, d); err != nil {
		return err
	}
	if sec := sectionOf(ctx); sec != nil {
		sec.mu.Lock()
		defer sec.mu.Unlock()
		sec.attempt++
	}
	return nil
}

// ConfirmActivity は、最後に始まった操作が DB で実行中だと、別の接続で確かめたことを記録します。
func (s *Section) ConfirmActivity() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ops) > 0 {
		s.reach(s.ops[len(s.ops)-1], EvidenceActivity)
	}
}

// ProveNotSent は、結果が不明の操作 opSeq を、送っていないと確かめたものに変えます。
// 送っていない証明は、呼び出し側が通信の記録で行います。
func (s *Section) ProveNotSent(opSeq int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range s.ops {
		if op.base.OpSeq == opSeq && op.result != nil && op.result.Outcome == OutcomeUnknown {
			op.result.Outcome = OutcomeNotSent
		}
	}
}

// SetRowsReturned は、最後の操作について、呼び出し側が最後まで受け取った行の数を記録します。
func (s *Section) SetRowsReturned(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ops) > 0 && s.ops[len(s.ops)-1].result != nil {
		s.ops[len(s.ops)-1].result.RowsReturned = new(n)
	}
}

// Record は、集めたものを 1 つの記録にします。接続を閉じ、すべての操作が終わった後に呼びます。
func (s *Section) Record(decision string, rows map[string]int, facts map[string]any) Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := Record{
		CaseID: s.caseID, SubCaseID: s.subCaseID, Observers: slices.Clone(s.observers), ConnectionErrors: slices.Clone(s.lost),
		Decision: decision, Rows: rows, Facts: facts,
	}
	for _, op := range s.ops {
		if op.span != nil {
			r.Spans = append(r.Spans, op.span.toSpan(op.base.OpSeq, SpanOp, s.rootSpanID, ParentRequest))
		}
		for _, p := range op.prepares {
			parent := ""
			if op.span != nil {
				parent = op.span.id
			}
			r.Spans = append(r.Spans, p.toSpan(op.base.OpSeq, SpanPrepare, parent, ParentOp))
		}
		r.EndNotices = append(r.EndNotices, EndNotice{OpSeq: op.base.OpSeq, Count: op.ends})
	}
	for _, e := range s.events {
		r.Events = append(r.Events, *e)
	}
	return r
}

func (s *Section) start(conn *pgconn.PgConn, wire, shape string, binds int) *operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.conns[conn]; !ok {
		s.conns[conn] = len(s.conns) + 1
	}
	if wire == "begin" {
		s.txCount++
		s.txSeq = s.txCount
	}
	op := &operation{section: s, wire: wire, base: Event{
		CaseID: s.caseID, SubCaseID: s.subCaseID, Attempt: s.attempt, TxSeq: s.txSeq, ConnSeq: s.conns[conn], OpSeq: len(s.ops) + 1,
	}}
	s.ops = append(s.ops, op)
	call := op.base
	call.Kind, call.SQLShape, call.BindCount = KindCall, shape, binds
	s.add(call)
	if wire == "commit" || wire == "rollback" {
		s.txSeq = 0
	}
	return op
}

func (s *Section) finishPrepare(op *operation, shape string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := op.base
	e.Kind, e.SQLShape = KindPrepare, shape
	e.Outcome, e.SQLState, _ = outcomeOf(err)
	s.add(e)
}

func (s *Section) finish(op *operation, tag pgconn.CommandTag, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.ends++
	if op.result != nil {
		return
	}
	result := op.base
	result.Kind = KindResult
	var lost *pgconn.PgError
	result.Outcome, result.SQLState, lost = outcomeOf(err)
	if lost != nil {
		s.lost = append(s.lost, ConnectionError{OpSeq: op.base.OpSeq, SQLState: lost.Code, Severity: severityOf(lost)})
	}
	if result.SQLState != "" {
		s.reach(op, EvidenceServerError)
	}
	if err == nil && (tag.Insert() || tag.Update() || tag.Delete()) {
		result.RowsAffected = new(tag.RowsAffected())
	}
	op.result = s.add(result)
	if kind := txKindOf(tag); err == nil && kind != "" {
		end := op.base
		end.Kind = kind
		s.add(end)
	}
}

func (s *Section) reach(op *operation, evidence string) {
	e := op.base
	e.Kind, e.Evidence = KindReached, evidence
	s.add(e)
}

func (s *Section) add(e Event) *Event {
	e.EventSeq = len(s.events) + 1
	s.events = append(s.events, &e)
	return &e
}

func (t *tracedSpan) toSpan(opSeq int, kind, expectedParentID, parent string) Span {
	if t.parent != expectedParentID {
		parent = ParentOther
	}
	return Span{OpSeq: opSeq, Kind: kind, Parent: parent, Ended: !t.recording()}
}

func sectionOf(ctx context.Context) *Section {
	sec, _ := ctx.Value(sectionKey{}).(*Section)
	return sec
}

func outcomeOf(err error) (string, string, *pgconn.PgError) {
	if err == nil || xerrors.Is(err, pgx.ErrNoRows) {
		return OutcomeOK, "", nil
	}
	var pgErr *pgconn.PgError
	switch {
	case xerrors.As(err, &pgErr) && severityOf(pgErr) == severityError:
		return OutcomeError, pgErr.Code, nil
	case pgErr != nil:
		return OutcomeUnknown, "", pgErr
	case pgconn.SafeToRetry(err):
		return OutcomeNotSent, "", nil
	default:
		return OutcomeUnknown, "", nil
	}
}

func txKindOf(tag pgconn.CommandTag) string {
	switch tag.String() {
	case tagBegin:
		return KindTxBegin
	case tagCommit:
		return KindTxCommit
	case tagRollback:
		return KindTxRollback
	default:
		return ""
	}
}
