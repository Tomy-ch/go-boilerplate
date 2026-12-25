package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	firstPoll        = 60 * time.Second
	pollInterval     = 20 * time.Second
	earliestSuccess  = 120 * time.Second
	arrivalLimit     = 5 * time.Minute
	completionLimit  = 60 * time.Minute
	requestTimeout   = 30 * time.Second
	eventTolerance   = time.Minute
	maxFilteredFiles = 3000
	setupGuide       = "docs/get-started/setup-repository.md"
	manualChange     = "BaseRefChangedEvent"
)

type event struct {
	PullRequest struct {
		Number    int       `json:"number"`
		UpdatedAt time.Time `json:"updated_at"` //nolint:tagliatelle // GitHub API の項目名
		Head      struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo struct {
				ID    int64 `json:"id"`
				Owner struct {
					Login string `json:"login"`
				} `json:"owner"`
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
	shared   bool
}

type verdict struct {
	missing    []string
	unfinished []workflowRun
	failed     []workflowRun
}

type failedRun struct {
	ID         int64  `json:"id"`
	RunAttempt int    `json:"run_attempt"` //nolint:tagliatelle // GitHub API の項目名
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"` //nolint:tagliatelle // GitHub API の項目名
	Path       string `json:"path"`
}

type reporter struct {
	summary string
	output  string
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
	r := reporter{summary: getenv("GITHUB_STEP_SUMMARY"), output: getenv("GITHUB_OUTPUT")}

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
	return r.verdict(result, g.selected)
}

func (g *gate) wait(ctx context.Context) (verdict, error) {
	g.clock.sleep(firstPoll)
	state, err := g.settledState(ctx)
	if err != nil {
		return verdict{}, err
	}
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
	}
}

func (g *gate) decided(ctx context.Context, result verdict, runs []workflowRun, elapsed time.Duration) (bool, error) {
	switch {
	case len(result.missing) > 0 && elapsed >= arrivalLimit:
		return true, nil
	case elapsed >= completionLimit:
		if len(result.unfinished) == 0 && len(result.failed) == 0 {
			return false, errNotFinished
		}
		return true, nil
	case len(result.missing) > 0 || len(result.unfinished) > 0 || elapsed < earliestSuccess:
		return false, nil
	case len(result.failed) > 0:
		return true, nil
	}
	self := slices.IndexFunc(runs, func(run workflowRun) bool { return run.ID == g.runID })
	if self < 0 {
		return false, nil
	}
	return g.confirm(ctx, runs[self].CreatedAt)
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
// 同じ head の PR がほかに見つかったときは false を返し、すべての run を見る判定をやり直させます。
func (g *gate) confirm(ctx context.Context, created time.Time) (bool, error) {
	state, err := g.client.pullRequest(ctx, g.owner, g.repo, g.event.PullRequest.Number)
	if err != nil {
		return false, err
	}
	if state.HeadSHA != g.event.PullRequest.Head.SHA || state.manuallyRetargeted().After(created) {
		return false, errPullRequestMoved
	}
	if g.shared {
		return true, nil
	}
	g.shared, err = g.client.sharesHead(ctx, g.event)
	return !g.shared, err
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
	head := g.event.PullRequest.Head
	counted := slices.DeleteFunc(slices.Clone(runs), func(run workflowRun) bool {
		return run.file() == gateFile || run.HeadRepository.ID != head.Repo.ID || run.HeadBranch != head.Ref ||
			run.CreatedAt.Before(state.CreatedAt) || !run.CreatedAt.After(retargeted)
	})
	slices.SortFunc(counted, func(a, b workflowRun) int {
		return cmp.Or(cmp.Compare(a.file(), b.file()), cmp.Compare(b.RunNumber, a.RunNumber))
	})
	if g.shared {
		return counted
	}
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

func (r reporter) verdict(result verdict, selected selection) error {
	if len(result.missing)+len(result.unfinished)+len(result.failed) == 0 {
		log.Printf("✅ 検査 %d 本の成功を確認しました", len(selected.required))
		return nil
	}
	var lines []string
	for _, name := range result.missing {
		log.Printf("::error::%s should run for this change but no run was created", name)
		lines = append(lines, "- `"+name+"`: 起動していません")
	}
	for _, run := range result.unfinished {
		log.Printf("::error::%s has not finished: %s", run.file(), run.HTMLURL)
		lines = append(lines, fmt.Sprintf("- [`%s`](%s): 終わっていません", run.file(), run.HTMLURL))
	}
	for _, run := range result.failed {
		log.Printf("::error::%s concluded %s: %s", run.file(), run.Conclusion, run.HTMLURL)
	}
	if len(lines) > 0 {
		text := "## CI Gate で成功を確認できなかった検査\n\n" + strings.Join(lines, "\n") + "\n"
		if err := appendTo(r.summary, text+selected.advice()); err != nil {
			return err
		}
	}
	if err := r.failedRuns(result.failed); err != nil {
		return err
	}
	return errNotSucceeded
}

func (r reporter) failedRuns(runs []workflowRun) error {
	if len(runs) == 0 {
		return nil
	}
	rows := make([]failedRun, 0, len(runs))
	for _, run := range runs {
		rows = append(rows, failedRun{
			ID: run.ID, RunAttempt: run.RunAttempt, Name: run.Name, Status: run.Status,
			Conclusion: run.Conclusion, HTMLURL: run.HTMLURL, Path: run.Path,
		})
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	return appendTo(r.output, "failed_runs="+string(raw)+"\n")
}

func (s selection) advice() string {
	text := "\n- base を手動で付け替えた PR は、閉じて開き直すと検査が走り直します。\n" +
		"- 本文の編集だけでも、この gate は進んだ base の宣言で判定し直します。base に検査が増えていれば、待つ検査も増えます。\n" +
		"- 同じ head の PR がほかに開いていると、その PR の結果も判定に入ります。\n"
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
