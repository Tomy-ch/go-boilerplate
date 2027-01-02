package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

const (
	pullRequestEvent = "pull_request"
	pullRequestLimit = 1000
	gateFile         = "ci-gate"
	statusCompleted  = "completed"
	stateOpen        = "OPEN"
	parallel         = 6
	readAttempts     = 3
	pollInterval     = 5 * time.Second
	pullRequestKeys  = "number,title,state,headRefOid,baseRefName,isCrossRepository,mergeStateStatus"
	runsEndpoint     = "repos/{owner}/{repo}/actions/runs"
)

var (
	errPullList = xerrors.New("❌ pull request の一覧を読めません")
	errRunList  = xerrors.New("❌ 実行の一覧がそろいません")
	errTooMany  = xerrors.New("❌ 開いている pull request が多すぎて、全部を読めません")
	errNoTotal  = xerrors.New("❌ 順番待ちの件数を読めません")
	errJobList  = xerrors.New("❌ 実行の job を読めません")
	errNotOpen  = xerrors.New("❌ 開いている pull request ではありません")
	errFork     = xerrors.New("❌ fork からの pull request は、実行を見分けられないので扱いません")
	errMoved    = xerrors.New("❌ 途中で pull request が変わりました。済んだ操作は make ci-queue で確かめてください")
	// runTitleRe は scripts/workflow/pr-checks/workflow.go の titleFormat に合わせる。
	runTitleRe   = regexp.MustCompile(`^pr=([0-9]+) base=(\S+) action=\S+$`)
	waitStatuses = []string{"queued", "pending", "waiting", "requested"}
)

type pullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Head   string `json:"headRefOid"`
	Base   string `json:"baseRefName"`
	Fork   bool   `json:"isCrossRepository"`
	Merge  string `json:"mergeStateStatus"`
}

type workflowRun struct {
	ID           int64               `json:"id"`
	Event        string              `json:"event"`
	Path         string              `json:"path"`
	Title        string              `json:"display_title"` //nolint:tagliatelle // GitHub API の項目名
	Status       string              `json:"status"`
	Conclusion   string              `json:"conclusion"`
	Number       int                 `json:"run_number"`    //nolint:tagliatelle // GitHub API の項目名
	Attempt      int                 `json:"run_attempt"`   //nolint:tagliatelle // GitHub API の項目名
	CreatedAt    time.Time           `json:"created_at"`    //nolint:tagliatelle // GitHub API の項目名
	PullRequests []linkedPullRequest `json:"pull_requests"` //nolint:tagliatelle // GitHub API の項目名
}

type linkedPullRequest struct {
	Number int `json:"number"`
}

type runPage struct {
	Total *int          `json:"total_count"`   //nolint:tagliatelle // GitHub API の項目名
	Runs  []workflowRun `json:"workflow_runs"` //nolint:tagliatelle // GitHub API の項目名
}

type jobPage struct {
	Total *int          `json:"total_count"` //nolint:tagliatelle // GitHub API の項目名
	Jobs  []workflowJob `json:"jobs"`
}

type workflowJob struct {
	Conclusion string `json:"conclusion"`
}

type github struct {
	runner exec.Runner
	sleep  func(ctx context.Context, d time.Duration) error
}

func (r workflowRun) name() string {
	file, _, _ := strings.Cut(r.Path, "@")
	base := path.Base(file)

	return strings.TrimSuffix(base, path.Ext(base))
}

func (r workflowRun) isGate() bool {
	return r.name() == gateFile
}

func (r workflowRun) finished() bool {
	return r.Status == statusCompleted
}

func (r workflowRun) belongsTo(pr pullRequest) bool {
	if title := runTitleRe.FindStringSubmatch(r.Title); title != nil && !r.isGate() {
		return title[1] == strconv.Itoa(pr.Number) && title[2] == pr.Base
	}

	return slices.ContainsFunc(r.PullRequests, func(linked linkedPullRequest) bool { return linked.Number == pr.Number })
}

func (g github) call(ctx context.Context, args ...string) ([]byte, error) {
	out, err := g.runner.Output(ctx, ".", nil, "gh", args)

	return out, xerrors.Wrap(err, "gh "+strings.Join(args, " "))
}

func (g github) pullRequests(ctx context.Context) ([]pullRequest, error) {
	out, err := g.call(ctx, "pr", "list", "--state", "open", "--limit", strconv.Itoa(pullRequestLimit), "--json", pullRequestKeys)
	if err != nil {
		return nil, err
	}
	var prs []pullRequest
	if err := json.Unmarshal(out, &prs); err != nil {
		return nil, xerrors.Wrap(err, "gh pr list")
	}
	if prs == nil {
		return nil, errPullList
	}
	if len(prs) >= pullRequestLimit {
		return nil, errTooMany
	}

	return prs, nil
}

func (g github) operable(ctx context.Context, number int) (pullRequest, error) {
	out, err := g.call(ctx, "pr", "view", strconv.Itoa(number), "--json", pullRequestKeys)
	if err != nil {
		return pullRequest{}, err
	}
	var pr pullRequest
	if err := json.Unmarshal(out, &pr); err != nil {
		return pullRequest{}, xerrors.Wrap(err, "gh pr view")
	}
	switch {
	case pr.Number != number || pr.State != stateOpen || pr.Head == "":
		return pullRequest{}, xerrors.Wrap(errNotOpen, "PR="+strconv.Itoa(number))
	case pr.Fork:
		return pullRequest{}, errFork
	}

	return pr, nil
}

func (g github) unchanged(ctx context.Context, before pullRequest) error {
	after, err := g.operable(ctx, before.Number)
	switch {
	case xerrors.Is(err, errNotOpen):
		return errMoved
	case err != nil:
		return err
	case after.Head != before.Head || after.Base != before.Base:
		return errMoved
	}

	return nil
}

func (g github) runs(ctx context.Context, pr pullRequest) ([]workflowRun, error) {
	for attempt := 1; ; attempt++ {
		runs, err := g.readRuns(ctx, pr.Head)
		if err == nil {
			// 総数は同じ先頭のほかの pull request の分も含むので、readRuns が数を確かめた後に絞る。
			return slices.DeleteFunc(runs, func(run workflowRun) bool { return !run.belongsTo(pr) }), nil
		}
		if !xerrors.Is(err, errRunList) || attempt == readAttempts {
			return nil, xerrors.Wrap(err, "#"+strconv.Itoa(pr.Number))
		}
		if err := g.sleep(ctx, pollInterval); err != nil {
			return nil, err
		}
	}
}

func (g github) readRuns(ctx context.Context, head string) ([]workflowRun, error) {
	out, err := g.call(ctx, "api", "--paginate", runsEndpoint+"?head_sha="+head+"&event="+pullRequestEvent+"&per_page=100")
	if err != nil {
		return nil, err
	}

	var runs []workflowRun
	total := -1
	for decoder := json.NewDecoder(bytes.NewReader(out)); ; {
		var page runPage
		err := decoder.Decode(&page)
		if xerrors.Is(err, io.EOF) {
			return runs, inspectRuns(runs, total)
		}
		if err != nil {
			return nil, xerrors.Wrap(err, "gh api")
		}
		if page.Total == nil || page.Runs == nil || total >= 0 && total != *page.Total {
			return nil, xerrors.Wrap(errRunList, "総数か実行が欠けているか、ページで総数が違います")
		}
		total = *page.Total
		runs = append(runs, page.Runs...)
	}
}

func inspectRuns(runs []workflowRun, total int) error {
	if len(runs) != total {
		return xerrors.Wrap(errRunList, fmt.Sprintf("総数 %d、読めた件数 %d", total, len(runs)))
	}
	seen := map[int64]bool{}
	for _, run := range runs {
		if run.ID == 0 || run.Event != pullRequestEvent || run.Path == "" || run.Status == "" || run.Attempt == 0 || run.Number == 0 ||
			run.PullRequests == nil || slices.Contains(run.PullRequests, linkedPullRequest{}) ||
			run.CreatedAt.IsZero() {
			return xerrors.Wrap(errRunList, fmt.Sprintf("実行 %d の値が欠けています", run.ID))
		}
		if seen[run.ID] {
			return xerrors.Wrap(errRunList, fmt.Sprintf("実行 %d が重なっています", run.ID))
		}
		seen[run.ID] = true
	}

	return nil
}

func latestRuns(runs []workflowRun) []workflowRun {
	sorted := slices.SortedFunc(slices.Values(runs), func(a, b workflowRun) int {
		return cmp.Or(cmp.Compare(a.name(), b.name()), cmp.Compare(b.Number, a.Number))
	})

	return slices.CompactFunc(sorted, func(a, b workflowRun) bool { return a.name() == b.name() })
}

func (g github) waiting(ctx context.Context) (int, error) {
	totals := make([]int, len(waitStatuses))
	group, ctx := errgroup.WithContext(ctx)
	for i, status := range waitStatuses {
		group.Go(func() error {
			out, err := g.call(ctx, "api", runsEndpoint+"?status="+status+"&per_page=1")
			if err != nil {
				return err
			}
			var page runPage
			if err := json.Unmarshal(out, &page); err != nil || page.Total == nil {
				return xerrors.Wrap(errNoTotal, status)
			}
			totals[i] = *page.Total

			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return 0, err
	}

	sum := 0
	for _, total := range totals {
		sum += total
	}

	return sum, nil
}

// interrupted は、runs のうち、今の回に取り消された job が在る実行を返す。
func (g github) interrupted(ctx context.Context, runs []workflowRun) ([]workflowRun, error) {
	hit := make([]bool, len(runs))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(parallel)
	for i, run := range runs {
		group.Go(func() error {
			out, err := g.call(ctx, "api", fmt.Sprintf("%s/%d/attempts/%d/jobs?per_page=100", runsEndpoint, run.ID, run.Attempt))
			if err != nil {
				return err
			}
			var page jobPage
			if err := json.Unmarshal(out, &page); err != nil || page.Total == nil || len(page.Jobs) != *page.Total {
				return xerrors.Wrap(errJobList, run.name())
			}
			hit[i] = slices.Contains(page.Jobs, workflowJob{Conclusion: conclusionCancelled})

			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}

	var found []workflowRun
	for i, run := range runs {
		if hit[i] {
			found = append(found, run)
		}
	}

	return found, nil
}

func (g github) post(ctx context.Context, runs []workflowRun, action string) map[int64]bool {
	failed := make([]bool, len(runs))
	var group errgroup.Group
	group.SetLimit(parallel)
	for i, run := range runs {
		group.Go(func() error {
			_, err := g.call(ctx, "api", "--method", "POST", "--silent", runsEndpoint+"/"+strconv.FormatInt(run.ID, 10)+"/"+action)
			failed[i] = err != nil

			return nil
		})
	}
	_ = group.Wait()

	refused := map[int64]bool{}
	for i, run := range runs {
		if failed[i] {
			refused[run.ID] = true
		}
	}

	return refused
}
