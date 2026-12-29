package sqlaudit

import (
	"context"
	"slices"
	"strings"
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
	tagCopy       = "COPY"
	noRows        = -1
)

var _ retry.Sleeper = AttemptSleeper{}

// SpanProbe は、ctx の span を読む口です。ID は span が無ければ空文字を返します。Parent は、ctx の span に実際に記録された親の ID です。
// BatchQueries は、ctx の span を直接の親とする Batch の文の span を開始順に並べ、それぞれが終了したかを返します。
// Lineage は、ctx の span の直接の親の名前と、rootID の span の子孫かを返します。nil なら、どちらも記録しません。
type SpanProbe struct {
	ID           func(context.Context) string
	Parent       func(context.Context) string
	Recording    func(context.Context) bool
	BatchQueries func(context.Context) []bool
	Lineage      func(ctx context.Context, rootID string) (parentName string, descends bool)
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
	binds    int
	span     *tracedSpan
	prepares []*tracedSpan
	result   *Event
	ends     int
	copying  bool
	selected int64
	prepared int
	batch    *batchProgress
}

type batchProgress struct {
	statements []batchStatement
	spans      []Span
	next       int
	broken     bool
	reported   bool
	closing    int
}

type batchStatement struct {
	wire string
	base Event
}

type tracedSpan struct {
	id         string
	parent     string
	parentName string
	inRequest  bool
	recording  func() bool
}

// OperationOf は、ctx が持つ操作の区間の ID と番号を返します。操作が無ければ ok は false です。
func OperationOf(ctx context.Context) (string, int, bool) {
	op, _ := ctx.Value(operationKey{}).(*operation)
	if op == nil {
		return "", 0, false
	}
	return op.base.SubCaseID, op.base.OpSeq, true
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
		s.reach(s.ops[len(s.ops)-1].base, EvidenceActivity)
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
// サーバーが返した札の行数と違うときは記録しません。
func (s *Section) SetRowsReturned(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op := s.lastFinished(); op != nil && op.selected == n {
		op.result.RowsReturned = new(n)
	}
}

// SetBusinessCount は、最後の操作について、呼び出し側が数えた業務の件数を記録します。
func (s *Section) SetBusinessCount(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op := s.lastFinished(); op != nil {
		op.result.BusinessCount = new(n)
	}
}

// StatementsWhileClosing は、Batch の結果の読み取りが、失敗か読み切りで終わった後に届いた実行の記録の数を返します。
func (s *Section) StatementsWhileClosing() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, op := range s.ops {
		if op.batch != nil {
			total += op.batch.closing
		}
	}
	return total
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
		if op.batch != nil {
			r.Spans = append(r.Spans, op.batch.spans...)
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
	op := &operation{section: s, wire: wire, binds: binds, selected: noRows, base: Event{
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

func (s *Section) queue(op *operation, statements []batchStatement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.batch = &batchProgress{statements: statements}
	for i := range op.batch.statements {
		statement := &op.batch.statements[i]
		call := op.base
		call.BatchSeq = i + 1
		call.Kind, call.SQLShape, call.BindCount = KindCall, statement.base.SQLShape, statement.base.BindCount
		s.add(call)
		statement.base = op.base
		statement.base.BatchSeq = i + 1
	}
}

func (s *Section) finishPrepare(op *operation, shape string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.prepared++
	e := op.base
	e.Kind, e.SQLShape = KindPrepare, shape
	e.Outcome, e.SQLState, _ = outcomeOf(err)
	s.add(e)
	if op.copying && err != nil {
		s.settle(op, pgconn.CommandTag{}, err)
	}
}

func (s *Section) executed(op *operation, sql string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := op.batch
	switch {
	case b == nil && op.wire == sql:
		s.reach(op.base, EvidenceStatementLog)
	case b == nil:
		return false
	case b.broken || b.next == len(b.statements):
		b.closing++
	case b.statements[b.next].wire == sql:
		s.reach(b.statements[b.next].base, EvidenceStatementLog)
	default:
		return false
	}
	return true
}

func (s *Section) expectsNext(op *operation, sql string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := op.batch
	return b != nil && b.next < len(b.statements) && b.statements[b.next].wire == sql
}

func (s *Section) finishBatchQuery(op *operation, tag pgconn.CommandTag, err error, spans []bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := op.batch
	if b == nil || b.next == len(b.statements) {
		return
	}
	base := b.statements[b.next].base
	b.next++
	for _, ended := range spans {
		b.spans = append(b.spans, Span{
			OpSeq: base.OpSeq, BatchSeq: base.BatchSeq, Kind: SpanBatchQuery, Parent: ParentOp, Ended: ended,
		})
	}
	lost := len(s.lost)
	result := s.conclude(base, tag, err)
	b.broken = err != nil
	b.reported = result.SQLState != "" || len(s.lost) > lost
}

func (s *Section) finish(op *operation, tag pgconn.CommandTag, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.ends++
	if op.result == nil {
		s.settle(op, tag, err)
	}
}

func (s *Section) settle(op *operation, tag pgconn.CommandTag, err error) {
	if op.batch != nil {
		s.settleBatch(op, err)
		return
	}
	op.result = s.conclude(op.base, tag, err)
	if err != nil {
		return
	}
	if tag.Select() {
		op.selected = tag.RowsAffected()
	}
	if kind := txKindOf(tag); kind != "" {
		end := op.base
		end.Kind = kind
		s.add(end)
	}
}

func (s *Section) settleBatch(op *operation, err error) {
	if op.batch.reported {
		result := op.base
		result.Kind = KindResult
		result.Outcome, result.SQLState, _ = outcomeOf(err)
		op.result = s.add(result)
	} else {
		op.result = s.conclude(op.base, pgconn.CommandTag{}, err)
	}
	for _, statement := range op.batch.statements[op.batch.next:] {
		rest := statement.base
		rest.Kind, rest.Outcome = KindResult, OutcomeUnknown
		if op.result.SQLState != "" {
			rest.Outcome = OutcomeNotExecuted
		}
		s.add(rest)
	}
}

func (s *Section) conclude(base Event, tag pgconn.CommandTag, err error) *Event {
	result := base
	result.Kind = KindResult
	var lost *pgconn.PgError
	result.Outcome, result.SQLState, lost = outcomeOf(err)
	if lost != nil {
		s.lost = append(s.lost, ConnectionError{OpSeq: base.OpSeq, SQLState: lost.Code, Severity: severityOf(lost)})
	}
	if result.SQLState != "" {
		s.reach(base, EvidenceServerError)
	}
	if err == nil && writes(tag) {
		result.RowsAffected = new(tag.RowsAffected())
	}
	return s.add(result)
}

func (s *Section) preparation(op *operation) (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return op.binds, op.prepared
}

func (s *Section) lastFinished() *operation {
	if len(s.ops) == 0 || s.ops[len(s.ops)-1].result == nil {
		return nil
	}
	return s.ops[len(s.ops)-1]
}

func (s *Section) reach(base Event, evidence string) {
	e := base
	e.Kind, e.Evidence = KindReached, evidence
	s.add(e)
}

func (s *Section) add(e Event) *Event {
	e.EventSeq = len(s.events) + 1
	s.events = append(s.events, &e)
	return &e
}

func (t *tracedSpan) toSpan(opSeq int, kind, expectedParentID, parent string) Span {
	switch {
	case t.parent == expectedParentID:
	case t.inRequest:
		parent = ParentInRequest
	default:
		parent = ParentOther
	}
	return Span{OpSeq: opSeq, Kind: kind, Parent: parent, ParentName: t.parentName, Ended: !t.recording()}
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

func writes(tag pgconn.CommandTag) bool {
	return tag.Insert() || tag.Update() || tag.Delete() || strings.HasPrefix(tag.String(), tagCopy)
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
