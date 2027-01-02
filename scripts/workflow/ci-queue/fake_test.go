package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	head     = "0123456789abcdef"
	prNumber = 7
)

var (
	errGh   = xerrors.New("gh が失敗しました")
	started = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
)

type brokenWriter struct{}

// fakeGh は、受け付けた操作による変化を、次の sleep で一覧に出す。
type fakeGh struct {
	mu      sync.Mutex
	pr      pullRequest
	runs    []workflowRun
	calls   []string
	posted  []string
	effects []func()
	// refuse と ignore は、操作を断る実行と、受け付けても変わらない実行。
	refuse map[int64]bool
	ignore map[int64]bool
	// jobs は、実行ごとの job の結果。
	jobs map[int64][]workflowJob
	// onPost は、操作を受け付けた直後に呼ぶ。
	onPost   func(id int64)
	answer   func(call string) ([]byte, bool, error)
	sleeps   int
	sleepErr error
}

func (brokenWriter) Write([]byte) (int, error) {
	return 0, errGh
}

func newFakeGh(runs ...workflowRun) *fakeGh {
	return &fakeGh{
		pr:   pullRequest{Number: prNumber, Title: "題", State: stateOpen, Head: head, Base: "main", Merge: "CLEAN"},
		runs: runs, refuse: map[int64]bool{}, ignore: map[int64]bool{}, jobs: map[int64][]workflowJob{},
	}
}

func (f *fakeGh) Output(_ context.Context, _ string, _ []string, name string, args []string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)
	if f.answer != nil {
		if out, ok, err := f.answer(call); ok {
			return out, err
		}
	}

	switch {
	case strings.HasPrefix(call, "gh pr list"):
		return json.Marshal([]pullRequest{f.pr})
	case strings.HasPrefix(call, "gh pr view"):
		return json.Marshal(f.pr)
	case strings.Contains(call, "--method POST"):
		return nil, f.post(args[len(args)-1])
	case strings.Contains(call, "head_sha="+f.pr.Head+"&event=pull_request&"):
		return page(len(f.runs), f.runs...), nil
	case strings.Contains(call, "/jobs?"):
		return f.jobPage(args[len(args)-1])
	case strings.Contains(call, "?status="):
		return page(2), nil
	}

	return nil, xerrors.Wrap(errGh, call)
}

// beforeSecondView は、pull request を 2 回目に読む直前に change を呼ぶ。
func (f *fakeGh) beforeSecondView(change func()) {
	views := 0
	f.answer = func(call string) ([]byte, bool, error) {
		if strings.Contains(call, "pr view") {
			views++
			if views == 2 {
				change()
			}
		}

		return nil, false, nil
	}
}

// afterPost は、id への操作を受け付けたら、次の sleep で change を呼ぶ。
func (f *fakeGh) afterPost(id int64, change func()) {
	f.onPost = func(posted int64) {
		if posted == id {
			f.effects = append(f.effects, change)
		}
	}
}

func (f *fakeGh) github() github {
	return github{runner: f, sleep: f.sleep}
}

func (f *fakeGh) post(endpoint string) error {
	parts := strings.Split(endpoint, "/")
	id, err := strconv.ParseInt(parts[len(parts)-2], 10, 64)
	if err != nil {
		return err
	}
	action := parts[len(parts)-1]
	f.posted = append(f.posted, action+" "+strconv.FormatInt(id, 10))
	if f.refuse[id] {
		return errGh
	}
	if f.onPost != nil {
		f.onPost(id)
	}
	if !f.ignore[id] {
		f.effects = append(f.effects, func() { f.apply(id, action) })
	}

	return nil
}

func (f *fakeGh) jobPage(endpoint string) ([]byte, error) {
	for _, run := range f.runs {
		if strings.HasSuffix(endpoint, fmt.Sprintf("/runs/%d/attempts/%d/jobs?per_page=100", run.ID, run.Attempt)) {
			jobs := append([]workflowJob{}, f.jobs[run.ID]...)
			total := len(jobs)

			return json.Marshal(jobPage{Total: &total, Jobs: jobs})
		}
	}

	return nil, xerrors.Wrap(errGh, endpoint)
}

func (f *fakeGh) apply(id int64, action string) {
	i := slices.IndexFunc(f.runs, func(run workflowRun) bool { return run.ID == id })
	if action == "cancel" {
		f.runs[i].Status, f.runs[i].Conclusion = statusCompleted, conclusionCancelled

		return
	}
	f.runs[i].Status, f.runs[i].Conclusion = "queued", ""
	f.runs[i].Attempt++
}

func (f *fakeGh) sleep(context.Context, time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sleeps++
	effects := f.effects
	f.effects = nil
	for _, effect := range effects {
		effect()
	}

	return f.sleepErr
}

func answering(part, out string, err error) func(string) ([]byte, bool, error) {
	return func(call string) ([]byte, bool, error) { return []byte(out), strings.Contains(call, part), err }
}

func page(total int, runs ...workflowRun) []byte {
	body, err := json.Marshal(runPage{Total: &total, Runs: append([]workflowRun{}, runs...)})
	if err != nil {
		panic(err)
	}

	return body
}

// checkRun の outcome は、queued と in_progress なら状態、ほかは終わった実行の結果を表す。
func checkRun(id int64, name, outcome string) workflowRun {
	run := workflowRun{
		ID: id, Event: pullRequestEvent, Path: ".github/workflows/" + name + ".yaml", Title: "pr=7 base=main action=opened",
		Status: outcome, Number: int(id), Attempt: 1, PullRequests: []linkedPullRequest{}, CreatedAt: started.Add(time.Duration(id) * time.Minute),
	}
	if outcome != "queued" && outcome != statusInProgress {
		run.Status, run.Conclusion = statusCompleted, outcome
	}

	return run
}

func gateRun(id int64, outcome string) workflowRun {
	run := checkRun(id, gateFile, outcome)
	run.Title = "題"
	run.PullRequests = []linkedPullRequest{{Number: prNumber}}

	return run
}

func ids(runs []workflowRun) []int64 {
	list := make([]int64, 0, len(runs))
	for _, run := range runs {
		list = append(list, run.ID)
	}

	return list
}
