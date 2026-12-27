package main

import (
	"context"
	"encoding/json"
	"fmt"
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
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

type inspection struct {
	client *client
	git    gitRunner
	number int
}

// snapshot は、判定の前と後で比べる pull request の状態です。
type snapshot struct {
	event   event
	tip     string
	history pullRequestState
}

func runVerdict(
	ctx context.Context, number string, git gitRunner, token tokenSource, c clock, apiURL string,
) (string, error) {
	n, err := strconv.Atoi(number)
	if err != nil || n <= 0 {
		return "", errPullNumber
	}
	api, err := openClient(ctx, git, token, c, apiURL)
	if err != nil {
		return "", err
	}
	return inspection{client: api, git: git, number: n}.verdict(ctx)
}

func (i inspection) verdict(ctx context.Context) (string, error) {
	before, err := i.snapshot(ctx)
	if err != nil {
		return "", err
	}
	head := before.event.PullRequest.Head.SHA
	selected, err := i.selectChecks(ctx, before)
	if err != nil {
		return "", err
	}
	runs, err := i.client.workflowRuns(ctx, head)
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

	result := (&gate{event: before.event, selected: selected}).judge(runs, before.history)
	for _, row := range verdictRows(result, selected) {
		log.Print(row)
	}
	log.Print(unseen)
	if !result.passed() {
		return "", errNotSucceeded
	}
	log.Printf("✅ #%d の検査 %d 本の成功を確認しました（base %s、head は次の行）", i.number, len(result.succeeded), before.event.PullRequest.Base.Ref)
	return head, nil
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
	owner, name, _ := strings.Cut(i.client.repository, "/")
	if s.history, err = i.client.queryPullRequest(ctx, pullRequestHistoryQuery, owner, name, i.number); err != nil {
		return snapshot{}, err
	}
	if s.history.HeadSHA != pull.Head.SHA || !s.history.settledOn(pull.Base.Ref) {
		return snapshot{}, errPullRequestMoved
	}
	s.history.Timeline.Changes = widenReopened(s.history.Timeline.Changes)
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

// selectChecks は、base の先端へいま merge した木を手元で作り、その木で検査を選びます。
// GitHub の merge commit は base が進んでも作り直されないことがあるため使いません。
func (i inspection) selectChecks(ctx context.Context, s snapshot) (selection, error) {
	revs := revisions{base: s.tip, head: s.event.PullRequest.Head.SHA}
	if _, err := i.git(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin", revs.base, revs.head); err != nil {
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
		s.tip == other.tip && slices.Equal(s.history.Timeline.Changes, other.history.Timeline.Changes)
}

// settledOn は、base の変更の履歴が、いまの base まで届いているかを返します。
func (s pullRequestState) settledOn(base string) bool {
	last := base
	for _, change := range s.Timeline.Changes {
		if change.To != "" {
			last = change.To
		}
	}
	return last == base
}

// widenReopened は、開き直しの時刻を 1 秒早めます。
// 時刻は秒までしか無く、開き直しで起きた run が同じ秒に作られると、前の run と一緒に捨ててしまうためです。
func widenReopened(changes []baseChange) []baseChange {
	widened := slices.Clone(changes)
	for i, change := range widened {
		if change.To == "" {
			widened[i].CreatedAt = change.CreatedAt.Add(-time.Second)
		}
	}
	return widened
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
