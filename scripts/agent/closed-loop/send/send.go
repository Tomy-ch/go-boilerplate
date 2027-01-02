// Package send は、閉じた窓を Feedback Issue として送り出し、窓と Issue の対応を手元に控えます。
//
// 二重に起票しないため、作成の前に試行を記録し、作成の結果が分からなければ、次の送出で既存の Issue と照合します。
package send

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const (
	// pending は、窓をまだ送れていないことを表します。
	pending outcome = iota
	// settled は、この送出で窓を新たに公開せず、保留にも数えないことを表します。
	settled
	// sent は、窓に対応する Issue または観測コメントを確認したことを表します。
	sent
)

const (
	malformedReason = "計測値に決めた形でない行があるため、送りません。"
	repoFlag        = "--repo"
)

var (
	errNotRetryable = xerrors.New("再試行できる未確定の窓を指定してください")
	errLabelList    = xerrors.New("ラベル一覧の形式が不正です")
)

// Model は、プロンプトへの答えを返します。
type Model func(prompt string) (string, error)

// Sender は、窓の送出に使う外側です。
type Sender struct {
	Records  window.Records
	Observer Observer
	Git      origin.Command
	GitHub   origin.Command
	// Create は、Issue や観測コメントを作る gh です。送出が落ちても作成が終わるまでロックが続くよう、作成のプロセスに Lock の返した
	// ファイルを渡すものにします。
	Create origin.Command
	// Model が nil なら、保存済みの所見だけを起票します。
	Model  Model
	Now    time.Time
	Out    io.Writer
	ErrOut io.Writer
}

// outcome は、1 つの窓の送出の結果です。
type outcome int

// job は、送るべき窓です。target が nil なら、窓の記録が無く、既存の Issue との照合だけができます。
type job struct {
	windowID string
	target   *observed
}

// plan は、送出の前に決まる内容です。
type plan struct {
	store index
	// migrated は、store の旧い経路の保留を廃止したので、索引の保存が要るかどうかです。
	migrated bool
	attempts map[string]attempt
	jobs     []job
	// skipped は、中身が無くて送らない窓の数です。
	skipped int
}

// delivery は、1 回の送出の進み具合です。
type delivery struct {
	Sender

	state      state
	repository repository
	candidates candidates
	store      index
	attempts   map[string]attempt
	retry      bool
	workerSink int
	workerSeen map[string]issue.Observation
}

// Send は、閉じた窓の所見または worker の計測を送ります。呼び出し側は Lock を取っておく必要があります。
func (s Sender) Send(ctx context.Context) error {
	return s.run(ctx, "")
}

// Retry は、作成の結果が分からない窓 windowID だけを、既存の Issue と照合してから、無ければ送り直します。
// 呼び出し側は Lock を取っておく必要があります。
func (s Sender) Retry(ctx context.Context, windowID string) error {
	return s.run(ctx, windowID)
}

// DryRun は、送出候補の計測値を Out に書きます。GitHub に接続せず、状態も書きません。
func (s Sender) DryRun() error {
	p, err := s.plan("")
	if err != nil {
		return err
	}

	target, err := origin.Read(s.Git)
	if err != nil {
		return err
	}

	var text strings.Builder

	fmt.Fprintf(&text, "送出先 %s\n", target)

	planned := 0

	for _, j := range p.jobs {
		_, attempted := p.attempts[j.windowID]
		if j.target == nil || attempted || p.store.find(j.windowID) != nil {
			continue
		}

		observation := j.target.observation
		label := feedbackLabel
		if j.target.window.Worker && workerFinding(j.target.window.WorkerNote) == nil {
			label = issue.WorkerSinkLabel
			observation.Branch, observation.BranchState = "", ""
		}
		if s.malformed(j.windowID, observation) {
			continue
		}
		fmt.Fprintf(&text, "--- %s\nラベル: %s\n%s\n", observation.Title(), label, observation.Block())

		planned++
	}

	text.WriteString(p.result("送出予定", planned, len(p.jobs)-planned))

	_, err = io.WriteString(s.Out, text.String())

	return err
}

func (s Sender) run(ctx context.Context, only string) error {
	p, err := s.plan(only)
	if err != nil {
		return err
	}

	files := state{records: s.Records}

	if p.migrated {
		if err := files.saveIndex(p.store); err != nil {
			return err
		}
	}

	done, held, err := s.deliver(ctx, p, files, only != "")
	if err != nil {
		return err
	}

	_, err = io.WriteString(s.Out, p.result("送出", done, held))

	return err
}

// plan は、送るべき窓を集めます。only が空でなければ、その窓だけを対象にします。
func (s Sender) plan(only string) (plan, error) {
	files := state{records: s.Records}

	store, err := files.index()
	if err != nil {
		return plan{}, err
	}

	attempts, err := files.attempts()
	if err != nil {
		return plan{}, err
	}

	windows, err := window.Collect(os.DirFS(s.Records.Marks))
	if err != nil {
		return plan{}, err
	}

	p := plan{store: store, attempts: map[string]attempt{}}
	if only == "" {
		p.store, p.migrated = store.retire()
	}

	for _, a := range attempts {
		p.attempts[a.WindowID] = a
		p.add(a.WindowID)
	}

	for _, e := range p.store.Entries {
		if needsSend(&e) {
			p.add(e.WindowID)
		}
	}

	if only != "" {
		if err := p.restrict(only); err != nil {
			return plan{}, err
		}

		windows = slices.DeleteFunc(windows, func(w window.Window) bool { return w.ID != only })
	}

	for _, w := range windows {
		if w.FeedbackNote == "" && (w.Client() == event.OpenCode || (!w.Worker && w.Client() == event.Codex)) {
			continue
		}
		if _, closed := w.At(window.Closed); closed && !w.FeedbackFiltered && needsSend(p.store.find(w.ID)) {
			p.observe(w, s.Observer)
		}
	}

	return p, nil
}

func (p *plan) add(windowID string) int {
	i := slices.IndexFunc(p.jobs, func(j job) bool { return j.windowID == windowID })
	if i < 0 {
		p.jobs = append(p.jobs, job{windowID: windowID})
		i = len(p.jobs) - 1
	}

	return i
}

// restrict は、送るものを only の窓だけに絞ります。送り直せる窓でなければ失敗します。
func (p *plan) restrict(only string) error {
	p.jobs = slices.DeleteFunc(p.jobs, func(j job) bool { return j.windowID != only })
	if len(p.jobs) == 0 || !needsSend(p.store.find(only)) {
		return errNotRetryable
	}

	return nil
}

func (p *plan) observe(w window.Window, observer Observer) {
	target := observer.observe(w)
	if target == nil {
		p.skipped++

		return
	}

	p.jobs[p.add(w.ID)].target = target
}

// result は、件数の 1 行です。
func (p *plan) result(verb string, done, held int) string {
	retiredCount, uncertain := 0, 0

	for _, e := range p.store.Entries {
		if e.CandidateComment == retired {
			retiredCount++

			if e.FeedbackIssue == nil {
				uncertain++
			}
		}
	}

	counts := []string{fmt.Sprintf("%s %d 件", verb, done)}

	for _, item := range []struct {
		count  int
		format string
	}{
		{held, "作成結果未確定 %d 件"},
		{retiredCount, "旧コメント経路の廃止 %d 件"},
		{uncertain, "Issue 番号不明 %d 件（要確認）"},
		{p.skipped, "中身が無く送らなかった窓 %d 件"},
	} {
		if item.count > 0 {
			counts = append(counts, fmt.Sprintf(item.format, item.count))
		}
	}

	return strings.Join(counts, " / ") + "\n"
}

// deliver は、窓を順に送り、結び付けた数と保留にした数を返します。
func (s Sender) deliver(ctx context.Context, p plan, files state, retry bool) (int, int, error) {
	if len(p.jobs) == 0 {
		return 0, 0, nil
	}

	view, err := origin.View(s.Git, s.GitHub)
	if err != nil {
		return 0, 0, err
	}

	target, err := parseRepository(view)
	if err != nil {
		return 0, 0, err
	}

	out, err := s.GitHub("api", "--hostname", target.host, "--paginate", "--slurp", "repos/"+target.slug+"/issues?state=all&per_page=100")
	if err != nil {
		return 0, 0, xerrors.Wrap(err, "Issue の一覧を読めません")
	}

	existing, err := parseCandidates(out)
	if err != nil {
		return 0, 0, err
	}

	d := delivery{
		Sender: s, state: files, repository: target, candidates: existing, store: p.store, attempts: p.attempts, retry: retry,
	}
	counts := map[outcome]int{}

	for _, j := range p.jobs {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}

		result, err := d.settle(ctx, j)
		if err != nil {
			return 0, 0, err
		}

		counts[result]++
	}

	return counts[sent], counts[pending], nil
}

// settle は、窓を既存の Issue や観測コメントと照合し、送出できる経路を選びます。
func (d *delivery) settle(ctx context.Context, j job) (outcome, error) {
	previous := d.store.find(j.windowID)

	a, attempted := d.attempts[j.windowID]
	if attempted && a.Repository != d.repository.url {
		return d.hold(j.windowID, "試行時と現在の送出先を照合してください。"), nil
	}

	if !needsSend(previous) {
		if attempted && (previous.FeedbackIssue != nil || previous.WorkerObservation) {
			return settled, d.state.removeAttempt(j.windowID)
		}

		return settled, nil
	}

	kind, match := d.candidates.match(j.windowID, d.store.claimed())

	switch {
	case kind == conflict:
		return d.hold(j.windowID, "既存 Issue を一意に確定できません。"), nil
	case kind == found:
		return sent, d.register(j.windowID, match.number, match.observation.Branch, match.observation.ParentIssue, attempted)
	case j.target != nil && j.target.window.Worker && workerFinding(j.target.window.WorkerNote) == nil:
		return d.sendWorker(ctx, *j.target, attempted)
	case j.target == nil, !d.retry && (attempted || previous != nil):
		return d.hold(j.windowID,
			"未作成と確認し、前回の送出と gh が停止してから --retry-unconfirmed で対象窓を指定してください。"), nil
	default:
		return d.create(ctx, j.windowID, *j.target)
	}
}

// create は、根拠と具体的な改善案が揃った窓の Issue を作ります。
func (d *delivery) create(ctx context.Context, windowID string, target observed) (outcome, error) {
	if d.malformed(windowID, target.observation) {
		return pending, nil
	}

	observation, sections := target.observation, workerFinding(target.window.WorkerNote)
	if !target.window.Worker {
		observation, sections = d.summarize(target)
	}

	if err := ctx.Err(); err != nil {
		return pending, err
	}
	if !actionable(sections) {
		if !d.retry && (sections != nil || observation.SummaryState == issue.SummaryNoCandidates) {
			return settled, d.state.saveFiltered(windowID)
		}

		return settled, nil
	}

	kinds := observation.ModelKinds
	if target.window.Worker || target.window.FeedbackNote != "" {
		kinds = issue.KindsOf([]string{"feedback/" + sections["kind"]})
	}
	labels, err := d.labels(kinds)
	if err != nil {
		return d.hold(windowID, "分類ラベルの一覧を取得できません。次回の送出で作成します。"), ctx.Err()
	}

	observation.PR, observation.PRState = attribute(target.window, target.closedAt, func(args ...string) (string, error) {
		return d.GitHub(append(args, repoFlag, d.repository.name())...)
	})

	if d.malformed(windowID, observation) {
		return pending, nil
	}

	body := observation.Body(sections)

	args := []string{"issue", "create", repoFlag, d.repository.name(), "--title", observation.Title(), "--body", body}
	for _, name := range append([]string{feedbackLabel}, labels...) {
		args = append(args, "--label", name)
	}

	// 中断の後に始めると、作っていない Issue の試行が残り、次の送出が保留になる。
	if err := ctx.Err(); err != nil {
		return pending, err
	}

	if err := d.state.saveAttempt(attempt{WindowID: windowID, Repository: d.repository.url}); err != nil {
		return pending, err
	}

	number, ok := 0, false
	if out, err := d.Create(args...); err == nil {
		number, ok = d.repository.created(strings.TrimSpace(out))
	}

	if !ok || d.store.holds(number) {
		return d.hold(windowID, "作成応答を確認できません。次回は既存 Issue を照合します。"), ctx.Err()
	}

	return sent, d.register(windowID, number, observation.Branch, nil, true)
}

// summarize は、計測値と、所見または要約から公開できる内容を返します。
func (d *delivery) summarize(target observed) (issue.Observation, map[string]string) {
	observation := target.observation

	if target.window.FeedbackNote != "" {
		return observation, recordedFinding(target.window.FeedbackNote)
	}
	if d.Model == nil {
		observation.SummaryState = issue.SummaryDisabled

		return observation, nil
	}

	summary, reason := reading.Summarize(observation, target.events, []event.Client{event.Claude}, d.Model)
	if summary == nil {
		observation.SummaryState = reason

		return observation, nil
	}

	observation.ModelKinds = summary.Kinds
	if summary.Dropped > 0 {
		observation.DroppedSections = &summary.Dropped
	}

	return observation, summary.Sections
}

// labels は、分類のラベルのうち、リポジトリにあるものを返します。
func (d *delivery) labels(kinds []issue.Kind) ([]string, error) {
	if len(kinds) == 0 {
		return nil, nil
	}

	out, err := d.GitHub("label", "list", repoFlag, d.repository.name(), "--limit", "1000", "--json", "name")
	if err != nil {
		return nil, err
	}

	var listed []label

	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		return nil, err
	}

	if listed == nil {
		return nil, errLabelList
	}

	var names []string

	for _, kind := range kinds {
		if slices.ContainsFunc(listed, func(l label) bool { return l.Name != nil && *l.Name == kind.Label() }) {
			names = append(names, kind.Label())
		}
	}

	return names, nil
}

// register は、窓と Issue の対応を索引に書き、残っている試行を消します。parent は、索引に親が無いときだけ使います。
func (d *delivery) register(windowID string, number int, branch string, parent *int, attempted bool) error {
	e := entry{WindowID: windowID, Branch: branch, ParentIssue: parent, FeedbackIssue: &number, UpdatedAt: d.Now.Unix()}
	if previous := d.store.find(windowID); previous != nil && previous.ParentIssue != nil {
		e.ParentIssue = previous.ParentIssue
	}

	d.store = d.store.with(e)
	if err := d.state.saveIndex(d.store); err != nil {
		return err
	}

	if !attempted {
		return nil
	}

	return d.state.removeAttempt(windowID)
}

// malformed は、計測値を公開できなければ、理由を出して真を返します。
func (s Sender) malformed(windowID string, observation issue.Observation) bool {
	if reading.PublishableObservation(observation.Block()) {
		return false
	}

	s.hold(windowID, malformedReason)

	return true
}

// hold は、窓を保留にした理由を出します。
func (s Sender) hold(windowID, reason string) outcome {
	printable := strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}

		return r
	}, windowID)

	if reading.LooksSecret(windowID) {
		printable = "ID を伏せた窓"
	}

	_, _ = fmt.Fprintf(s.ErrOut, "%s は保留です。%s\n", printable, reason)

	return pending
}
