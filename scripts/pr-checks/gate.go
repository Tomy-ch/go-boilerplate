package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	firstPoll        = 60 * time.Second
	pollInterval     = 20 * time.Second
	earliestVerdict  = 120 * time.Second
	arrivalLimit     = 5 * time.Minute
	completionLimit  = 60 * time.Minute
	progressInterval = 5 * time.Minute
	requestTimeout   = 30 * time.Second
	eventTolerance   = time.Minute
	maxFilteredFiles = 3000
	maxListedJobs    = 20
	maxListedSteps   = 10
	maxNameLength    = 200
	artifactDiffStep = "Fail if diff exists"
	setupGuide       = "docs/get-started/setup-repository.md"
	manualChange     = "BaseRefChangedEvent"
	automaticChange  = "AutomaticBaseChangeSucceededEvent"
)

var runTitleRe = regexp.MustCompile(`^pr=([0-9]+) base=(\S+) action=\S+$`)

type event struct {
	PullRequest struct {
		Number    int       `json:"number"`
		UpdatedAt time.Time `json:"updated_at"` //nolint:tagliatelle // GitHub API の項目名
		Head      struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref  string `json:"ref"`
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"base"`
	} `json:"pull_request"` //nolint:tagliatelle // GitHub API の項目名
	Changes struct {
		Base *struct {
			Ref struct {
				From string `json:"from"`
			} `json:"ref"`
		} `json:"base"`
	} `json:"changes"`
}

type gate struct {
	client   *client
	clock    clock
	started  time.Time
	event    event
	owner    string
	repo     string
	runID    int64
	selected selection
}

type verdict struct {
	missing    []string
	unfinished []workflowRun
	failed     []workflowRun
	succeeded  []workflowRun
}

type progress struct {
	waiting  string
	reported time.Duration
}

type reporter struct {
	summary string
}

func (e event) destination() destination {
	head, base := e.PullRequest.Head, e.PullRequest.Base
	fromLine := strings.HasPrefix(head.Ref, "release/") || strings.HasPrefix(head.Ref, "hotfix/")
	return destination{
		branch: base.Ref,
		promotion: fromLine && head.Repo.ID == base.Repo.ID &&
			slices.Contains([]string{"develop", "staging", "production"}, base.Ref),
	}
}

func runGate(ctx context.Context, getenv func(string) string, git gitRunner, c clock) error {
	raw, err := os.ReadFile(getenv("GITHUB_EVENT_PATH"))
	if err != nil {
		return err
	}
	var e event
	if err := json.Unmarshal(raw, &e); err != nil {
		return err
	}
	runID, err := strconv.ParseInt(getenv("GITHUB_RUN_ID"), 10, 64)
	if err != nil {
		return err
	}
	owner, repo, _ := strings.Cut(getenv("GITHUB_REPOSITORY"), "/")

	g := &gate{clock: c, started: c.now(), event: e, owner: owner, repo: repo, runID: runID}
	g.client = &client{
		http: &http.Client{Timeout: requestTimeout}, clock: c, deadline: g.started.Add(completionLimit),
		apiURL: getenv("GITHUB_API_URL"), graphqlURL: getenv("GITHUB_GRAPHQL_URL"),
		repository: getenv("GITHUB_REPOSITORY"), token: getenv("GH_TOKEN"),
	}
	r := reporter{summary: getenv("GITHUB_STEP_SUMMARY")}

	g.selected, err = selectChecks(ctx, git, e.PullRequest.Head.SHA, e.destination())
	if err != nil {
		return r.failure(err, g.selected)
	}
	if err := r.released(g.selected); err != nil {
		return err
	}
	log.Printf("待つ検査 %d 本: %s", len(g.selected.required), strings.Join(g.selected.required, ", "))

	result, err := g.wait(ctx)
	if err != nil {
		return r.failure(err, g.selected)
	}
	return r.verdict(result, g.selected, g.failureDetails(ctx, result.failed))
}

func (g *gate) wait(ctx context.Context) (verdict, error) {
	g.clock.sleep(firstPoll)
	state, err := g.settledState(ctx)
	if err != nil {
		return verdict{}, err
	}
	var seen progress
	for ; ; g.clock.sleep(pollInterval) {
		elapsed := g.clock.now().Sub(g.started)
		runs, err := g.client.workflowRuns(ctx, g.event.PullRequest.Head.SHA)
		if err != nil {
			return verdict{}, err
		}
		result := g.judge(runs, state)
		done, err := g.decided(ctx, result, runs, elapsed)
		if err != nil || done {
			return result, err
		}
		seen.report(result.waiting(), elapsed)
	}
}

func (g *gate) decided(ctx context.Context, result verdict, runs []workflowRun, elapsed time.Duration) (bool, error) {
	switch {
	case elapsed < earliestVerdict:
		return false, nil
	case len(result.failed) > 0, len(result.missing) > 0 && elapsed >= arrivalLimit:
		return true, nil
	case elapsed >= completionLimit:
		if len(result.unfinished) == 0 {
			return false, errNotFinished
		}
		return true, nil
	case len(result.missing) > 0, len(result.unfinished) > 0:
		return false, nil
	}
	self := slices.IndexFunc(runs, func(run workflowRun) bool { return run.ID == g.runID })
	if self < 0 {
		return false, nil
	}
	return true, g.confirm(ctx, runs[self].CreatedAt)
}

// settledState は、この gate を起動した base の付け替えが、手動か自動かを判別できるまで待ちます。
func (g *gate) settledState(ctx context.Context) (pullRequestState, error) {
	for {
		state, err := g.client.pullRequest(ctx, g.owner, g.repo, g.event.PullRequest.Number)
		if err != nil || g.recorded(state) {
			return state, err
		}
		if g.clock.now().Sub(g.started) >= arrivalLimit {
			return state, errBaseChangeUnknown
		}
		g.clock.sleep(pollInterval)
	}
}

func (g *gate) recorded(state pullRequestState) bool {
	if g.event.Changes.Base == nil {
		return true
	}
	return slices.ContainsFunc(state.Timeline.Changes, func(change baseChange) bool {
		return change.From == g.event.Changes.Base.Ref.From &&
			change.To == g.event.PullRequest.Base.Ref &&
			!change.CreatedAt.Before(g.event.PullRequest.UpdatedAt.Add(-eventTolerance))
	})
}

// confirm は、緑を返す直前に PR が変わっていないことを確かめます。
func (g *gate) confirm(ctx context.Context, created time.Time) error {
	state, err := g.client.pullRequest(ctx, g.owner, g.repo, g.event.PullRequest.Number)
	if err != nil {
		return err
	}
	if state.HeadSHA != g.event.PullRequest.Head.SHA || state.manuallyRetargeted().After(created) {
		return errPullRequestMoved
	}
	return nil
}

func (s pullRequestState) manuallyRetargeted() time.Time {
	var last time.Time
	for _, change := range s.Timeline.Changes {
		if change.Type == manualChange && change.CreatedAt.After(last) {
			last = change.CreatedAt
		}
	}
	return last
}

func (s pullRequestState) automaticallyLeft() []string {
	retargeted := s.manuallyRetargeted()
	var left []string
	for _, change := range s.Timeline.Changes {
		if change.Type == automaticChange && change.CreatedAt.After(retargeted) {
			left = append(left, change.From)
		}
	}
	return left
}

func (g *gate) judge(runs []workflowRun, state pullRequestState) verdict {
	current := g.currentRuns(runs, state)
	arrived := map[string]bool{}
	var result verdict
	for _, run := range current {
		arrived[run.file()] = true
		switch {
		case run.Status != statusCompleted:
			result.unfinished = append(result.unfinished, run)
		case run.Conclusion != conclusionSuccess:
			result.failed = append(result.failed, run)
		default:
			result.succeeded = append(result.succeeded, run)
		}
	}
	for _, name := range g.selected.required {
		if !arrived[name] {
			result.missing = append(result.missing, name)
		}
	}
	return result
}

func (g *gate) currentRuns(runs []workflowRun, state pullRequestState) []workflowRun {
	retargeted := state.manuallyRetargeted()
	bases := append(state.automaticallyLeft(), g.event.PullRequest.Base.Ref)
	head := g.event.PullRequest.Head
	counted := slices.DeleteFunc(slices.Clone(runs), func(run workflowRun) bool {
		return run.file() == gateFile || run.HeadRepository.ID != head.Repo.ID || run.HeadBranch != head.Ref ||
			run.CreatedAt.Before(state.CreatedAt) || !run.CreatedAt.After(retargeted) ||
			!run.startedFor(g.event.PullRequest.Number, bases)
	})
	slices.SortFunc(counted, func(a, b workflowRun) int {
		return cmp.Or(cmp.Compare(a.file(), b.file()), cmp.Compare(b.RunNumber, a.RunNumber))
	})
	return slices.CompactFunc(counted, func(a, b workflowRun) bool { return a.file() == b.file() })
}

func (r workflowRun) file() string {
	file, _, _ := strings.Cut(r.Path, "@")
	return path.Base(file)
}

func (r reporter) released(selected selection) error {
	if len(selected.released) == 0 && len(selected.promoted) == 0 {
		return nil
	}
	lines := make([]string, 0, len(selected.released)+len(selected.promoted))
	for _, name := range selected.released {
		log.Printf("::warning::%s was not waited for: its workflow is gone and the base marks it removable", name)
		lines = append(lines, "- `"+name+"`: base の宣言に `removable` があります")
	}
	for _, name := range selected.promoted {
		log.Printf("::warning::%s was not waited for: its workflow is gone and this pull request is a promotion", name)
		lines = append(lines, "- `"+name+"`: 昇格の PR です。base の宣言に `removable` はありません")
	}
	return appendTo(r.summary, "## 待たなかった検査\n\n次の検査は workflow が消えています。\n\n"+
		strings.Join(lines, "\n")+"\n")
}

func (r reporter) failure(cause error, selected selection) error {
	log.Printf("::error::CI Gate could not decide: %s", strings.ReplaceAll(cause.Error(), "\n", "%0A"))
	text := "## CI Gate で判定できませんでした\n\n" + cause.Error() + "\n"
	if err := appendTo(r.summary, text+selected.advice()); err != nil {
		return err
	}
	return cause
}

func (r reporter) verdict(result verdict, selected selection, details string) error {
	rows := make([]string, 0, len(result.missing)+len(result.failed)+len(result.unfinished)+len(result.succeeded))
	for _, name := range result.missing {
		log.Printf("::error::%s should run for this change but no run was created", label(name))
		rows = append(rows, "| `"+label(name)+"` | ❌ 起動していません |")
	}
	for _, run := range result.failed {
		log.Printf("::error::%s concluded %s: %s", label(run.file()), run.Conclusion, run.HTMLURL)
		rows = append(rows, run.row("❌ "+run.Conclusion))
	}
	for _, run := range result.unfinished {
		if len(result.failed) == 0 {
			log.Printf("::error::%s has not finished: %s", label(run.file()), run.HTMLURL)
		}
		rows = append(rows, run.row("⏳ 終わっていません"))
	}
	for _, run := range result.succeeded {
		rows = append(rows, run.row("✅ 成功"))
	}
	text := "## CI Gate の判定\n\n| 検査 | 状態 |\n| --- | --- |\n" + strings.Join(rows, "\n") + "\n" + details
	if result.passed() {
		log.Printf("✅ 検査 %d 本の成功を確認しました", len(selected.required))
		return appendTo(r.summary, text)
	}
	if err := appendTo(r.summary, text+selected.advice()); err != nil {
		return err
	}
	return errNotSucceeded
}

func (r workflowRun) startedFor(number int, bases []string) bool {
	title := runTitleRe.FindStringSubmatch(r.Title)
	return title != nil && title[1] == strconv.Itoa(number) && slices.Contains(bases, title[2])
}

func (r workflowRun) row(state string) string {
	return fmt.Sprintf("| [`%s`](%s) | %s |", label(r.file()), r.HTMLURL, state)
}

func (v verdict) passed() bool {
	return len(v.missing)+len(v.unfinished)+len(v.failed) == 0
}

func (v verdict) waiting() string {
	names := slices.Clone(v.missing)
	for _, run := range v.unfinished {
		names = append(names, run.file())
	}
	for i, name := range names {
		names[i] = label(name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// report は、待っている検査が前回から変わったときと、変わらないまま progressInterval がたったときに書きます。
func (p *progress) report(waiting string, elapsed time.Duration) {
	if waiting == "" || waiting == p.waiting && elapsed-p.reported < progressInterval {
		return
	}
	p.waiting, p.reported = waiting, elapsed
	log.Printf("%s 経過。待っている検査: %s", elapsed.Round(time.Second), waiting)
}

func (g *gate) failureDetails(ctx context.Context, failed []workflowRun) string {
	var text strings.Builder
	for _, run := range failed {
		fmt.Fprintf(&text, "\n### [`%s`](%s)\n\n", label(run.file()), run.HTMLURL)
		jobs, err := g.client.jobs(ctx, run)
		if err != nil {
			log.Printf("%s のジョブを読めませんでした: %v", label(run.file()), err)
			text.WriteString("ジョブの情報を取得できませんでした。リンク先のログを見てください。\n")
			continue
		}
		text.WriteString(describeJobs(jobs))
	}
	return text.String()
}

func describeJobs(jobs []workflowJob) string {
	failed := slices.DeleteFunc(slices.Clone(jobs), func(job workflowJob) bool { return !unsuccessful(job.Conclusion) })
	if len(failed) == 0 {
		return "失敗したジョブは記録されていません。\n"
	}
	var lines []string
	for _, job := range failed[:min(len(failed), maxListedJobs)] {
		lines = append(lines, plainText(job.Name)+" ("+plainText(job.Conclusion)+")")
		steps := slices.DeleteFunc(slices.Clone(job.Steps), func(step workflowStep) bool { return !unsuccessful(step.Conclusion) })
		for _, step := range steps[:min(len(steps), maxListedSteps)] {
			lines = append(lines, "  - "+plainText(step.Name)+" ("+plainText(step.Conclusion)+")")
			if step.Name == artifactDiffStep {
				lines = append(lines, "    再生成した成果物に差分があります。")
			}
		}
	}
	if len(failed) > maxListedJobs {
		lines = append(lines, "ほかのジョブはリンク先を見てください。")
	}
	return "<pre>" + strings.Join(lines, "\n") + "</pre>\n"
}

func unsuccessful(conclusion string) bool {
	return !slices.Contains([]string{"", conclusionSuccess, "skipped", "neutral"}, conclusion)
}

// plainText は、PR が決められる名前を、要約の HTML を崩さない 1 行の文字列にします。
func plainText(name string) string {
	line := visible(name)
	if runes := []rune(line); len(runes) > maxNameLength {
		line = string(runes[:maxNameLength])
	}
	return html.EscapeString(line)
}

// label は、PR が決められるファイル名を、Markdown のコードと表を崩さない 1 行の文字列にします。
func label(name string) string {
	return strings.NewReplacer("`", "'", "|", "/").Replace(visible(name))
}

func visible(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsGraphic(r) {
			return r
		}
		return ' '
	}, name)
}

func (s selection) advice() string {
	text := "\n- base を手動で付け替えた PR は、閉じて開き直すと検査が走り直します。\n" +
		"- 本文の編集だけでも、この gate は進んだ base の宣言で判定し直します。base に検査が増えていれば、待つ検査も増えます。\n" +
		"- 題に PR の番号と base が残っていない古い実行は数えません。push するか、PR を閉じて開き直してください。\n"
	if note := s.note(); note != "" {
		text += "- " + note + "。\n"
	}
	return text
}

func appendTo(file, text string) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, filePerm) //nolint:gosec // runner が渡すパス
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
