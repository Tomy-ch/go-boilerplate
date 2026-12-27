package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	verdictCommand = "verdict"
	verdictArgs    = 2
	stateOpen      = "open"
	unseen         = "見ていないもの: 未解決の会話、レビュー、GitHub Actions 以外の検査（SonarCloud など）、静的解析の新しい指摘"

	eventBaseChanged = "BaseRefChangedEvent"
	eventBaseMoved   = "AutomaticBaseChangeSucceededEvent"
	eventReopened    = "ReopenedEvent"
	eventForcePushed = "HeadRefForcePushedEvent"

	pullHistoryQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      state
      headRefOid
      baseRefName
      createdAt
      timelineItems(last: 100, itemTypes: [
        BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT, REOPENED_EVENT, HEAD_REF_FORCE_PUSHED_EVENT
      ]) {
        nodes {
          __typename
          ... on BaseRefChangedEvent { createdAt from: previousRefName to: currentRefName }
          ... on AutomaticBaseChangeSucceededEvent { createdAt from: oldBase to: newBase }
          ... on ReopenedEvent { createdAt }
          ... on HeadRefForcePushedEvent { createdAt }
        }
      }
    }
  }
}`
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

type inspection struct {
	client *client
	git    gitRunner
	number int
}

type snapshot struct {
	event   event
	tip     string
	history pullHistory
}

type pullHistory struct {
	State     string    `json:"state"`
	HeadSHA   string    `json:"headRefOid"`
	BaseRef   string    `json:"baseRefName"`
	CreatedAt time.Time `json:"createdAt"`
	Timeline  struct {
		Events []historyEvent `json:"nodes"`
	} `json:"timelineItems"`
}

type historyEvent struct {
	Type      string    `json:"__typename"` //nolint:tagliatelle // GraphQL の項目名
	CreatedAt time.Time `json:"createdAt"`
	From      string    `json:"from"`
	To        string    `json:"to"`
}

func runVerdict(
	ctx context.Context, number string, out io.Writer, git gitRunner, token tokenSource, c clock, apiURL string,
) error {
	n, err := strconv.Atoi(number)
	if err != nil || n <= 0 {
		return errPullNumber
	}
	api, err := openClient(ctx, git, token, c, apiURL)
	if err != nil {
		return err
	}
	head, err := inspection{client: api, git: git, number: n}.verdict(ctx)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, head+"\n")
	return err
}

func (i inspection) verdict(ctx context.Context) (string, error) {
	before, err := i.snapshot(ctx)
	if err != nil {
		return "", err
	}
	selected, err := i.selectChecks(ctx, before)
	if err != nil {
		return "", err
	}
	result, err := i.judge(ctx, before, selected)
	if err != nil {
		return "", err
	}
	after, err := i.snapshot(ctx)
	if err != nil {
		return "", err
	}
	if !before.same(after) {
		return "", errPullRequestMoved
	}
	if result.passed() {
		// 緑を読んだ後に始まった再実行は、head も base も変えない。
		if result, err = i.judge(ctx, before, selected); err != nil {
			return "", err
		}
	}

	for _, row := range verdictRows(result, selected) {
		log.Print(row)
	}
	log.Print(unseen)
	if !result.passed() {
		return "", errNotSucceeded
	}
	pull := before.event.PullRequest
	log.Printf("✅ #%d の検査 %d 本の成功を確認しました（base %s、head は次の行）", i.number, len(result.succeeded), pull.Base.Ref)
	return pull.Head.SHA, nil
}

func (i inspection) judge(ctx context.Context, s snapshot, selected selection) (verdict, error) {
	runs, err := i.client.workflowRuns(ctx, s.event.PullRequest.Head.SHA)
	if err != nil {
		return verdict{}, err
	}
	for _, run := range runs {
		if run.RunNumber == 0 || run.Title == "" || run.HeadBranch == "" || run.HeadRepository.ID == 0 {
			return verdict{}, &detailError{errRunList, fmt.Sprintf("run %d に欠けた値があります", run.ID)}
		}
	}
	runs = slices.DeleteFunc(runs, s.history.outdates)
	return (&gate{event: s.event, selected: selected}).judge(runs, s.history.state()), nil
}

func (i inspection) snapshot(ctx context.Context) (snapshot, error) {
	var s snapshot
	var err error
	if s.event, err = i.pullRequest(ctx); err != nil {
		return snapshot{}, err
	}
	pull := s.event.PullRequest
	if s.tip, err = remoteTip(ctx, i.git, branchRefPrefix+pull.Base.Ref); err != nil {
		return snapshot{}, err
	}
	if s.tip == "" {
		return snapshot{}, &detailError{errBaseGone, pull.Base.Ref}
	}
	if s.history, err = i.history(ctx); err != nil {
		return snapshot{}, err
	}
	if !s.history.settledOn(pull.Head.SHA, pull.Base.Ref) {
		return snapshot{}, errPullRequestMoved
	}
	return s, nil
}

func (i inspection) pullRequest(ctx context.Context) (event, error) {
	var raw json.RawMessage
	endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d", i.client.apiURL, i.client.repository, i.number)
	if err := i.client.call(ctx, http.MethodGet, endpoint, nil, &raw); err != nil {
		return event{}, err
	}
	var e event
	if err := json.Unmarshal(raw, &e.PullRequest); err != nil {
		return event{}, err
	}
	var status struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return event{}, err
	}
	pull := e.PullRequest
	switch {
	case status.State != stateOpen:
		return event{}, &detailError{errNotOpen, "#" + strconv.Itoa(i.number)}
	case pull.Number != i.number, !shaRe.MatchString(pull.Head.SHA), pull.Head.Ref == "", pull.Base.Ref == "",
		pull.Head.Repo.ID == 0, pull.Base.Repo.ID == 0:
		return event{}, &detailError{errPullRequest, "#" + strconv.Itoa(i.number)}
	}
	return e, nil
}

func (i inspection) history(ctx context.Context) (pullHistory, error) {
	owner, name, _ := strings.Cut(i.client.repository, "/")
	raw, err := i.client.queryPullRequest(ctx, pullHistoryQuery, owner, name, i.number)
	if err != nil {
		return pullHistory{}, err
	}
	var h pullHistory
	if err := json.Unmarshal(raw, &h); err != nil {
		return pullHistory{}, err
	}
	if h.CreatedAt.IsZero() || h.Timeline.Events == nil {
		return pullHistory{}, &detailError{errHistory, "作成時刻か履歴の一覧がありません"}
	}
	for _, e := range h.Timeline.Events {
		if e.CreatedAt.IsZero() || !e.readable() {
			return pullHistory{}, &detailError{errHistory, "読めない項目があります: " + label(e.Type)}
		}
	}
	return h, nil
}

// selectChecks は、base の先端へいま merge した木を手元で作り、その木で検査を選びます。
// GitHub の merge commit は base が進んでも作り直されないことがあるため使いません。
func (i inspection) selectChecks(ctx context.Context, s snapshot) (selection, error) {
	revs := revisions{base: s.tip, head: s.event.PullRequest.Head.SHA}
	if _, err := i.git(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-prune", "--no-recurse-submodules",
		"--no-auto-maintenance", "--refmap=", "origin", revs.base, revs.head); err != nil {
		return selection{}, err
	}
	tree, err := i.git(ctx, "merge-tree", "--write-tree", revs.base, revs.head)
	if err != nil {
		return selection{}, &detailError{errMergeTree, err.Error()}
	}
	revs.merged = strings.TrimSpace(tree)
	for _, rev := range []string{revs.base, revs.merged} {
		decls, err := declarationsAt(ctx, i.git, rev)
		if err != nil {
			return selection{}, err
		}
		if decls == nil {
			return selection{}, &detailError{errNoDeclaration, rev}
		}
	}
	return selectFrom(ctx, i.git, revs, s.event.destination())
}

func (s snapshot) same(other snapshot) bool {
	return s.event.PullRequest.Head == other.event.PullRequest.Head &&
		s.event.PullRequest.Base == other.event.PullRequest.Base &&
		s.tip == other.tip && slices.Equal(s.history.Timeline.Events, other.history.Timeline.Events)
}

func (h pullHistory) settledOn(head, base string) bool {
	last := base
	for _, change := range h.state().Timeline.Changes {
		last = change.To
	}
	return strings.EqualFold(h.State, stateOpen) && h.HeadSHA == head && h.BaseRef == base && last == base
}

// state は、base の変更だけを、gate の判定が読む形で返します。
func (h pullHistory) state() pullRequestState {
	state := pullRequestState{HeadSHA: h.HeadSHA, CreatedAt: h.CreatedAt}
	for _, e := range h.Timeline.Events {
		if e.changesBase() {
			state.Timeline.Changes = append(state.Timeline.Changes, baseChange{CreatedAt: e.CreatedAt, From: e.From, To: e.To})
		}
	}
	return state
}

// outdates は、開き直しか強制 push より前に起きた run かを返します。
// 時刻は秒までしか無いので、同じ秒の run は、その操作で起きたと名前で分かるものだけを残します。
func (h pullHistory) outdates(run workflowRun) bool {
	actions := map[string]string{eventReopened: "reopened", eventForcePushed: "synchronize"}
	return slices.ContainsFunc(h.Timeline.Events, func(e historyEvent) bool {
		action, restarts := actions[e.Type]
		return restarts && (run.CreatedAt.Before(e.CreatedAt) ||
			run.CreatedAt.Equal(e.CreatedAt) && !strings.HasSuffix(run.Title, " action="+action))
	})
}

func (e historyEvent) changesBase() bool {
	return e.Type == eventBaseChanged || e.Type == eventBaseMoved
}

func (e historyEvent) readable() bool {
	return e.changesBase() && e.To != "" || e.Type == eventReopened || e.Type == eventForcePushed
}

func verdictRows(result verdict, selected selection) []string {
	var rows []string
	for _, name := range slices.Concat(selected.released, selected.promoted) {
		rows = append(rows, "⚠️ "+label(selected.name(name))+": workflow が消えているので待ちません")
	}
	for _, name := range result.missing {
		rows = append(rows, "❌ "+label(selected.name(name))+": 起動していません")
	}
	for _, run := range result.failed {
		rows = append(rows, "❌ "+label(selected.name(run.file()))+": "+label(run.Conclusion)+" "+run.HTMLURL)
	}
	for _, run := range result.unfinished {
		rows = append(rows, "⏳ "+label(selected.name(run.file()))+": 終わっていません "+run.HTMLURL)
	}
	for _, run := range result.succeeded {
		rows = append(rows, "✅ "+label(selected.name(run.file()))+": 成功")
	}
	if note := selected.note(); note != "" {
		rows = append(rows, note)
	}
	return rows
}
