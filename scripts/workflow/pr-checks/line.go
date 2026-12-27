package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	dispatchEvent    = "workflow_dispatch"
	dispatchInterval = time.Second
	lineLimit        = 5 * time.Minute
	githubHost       = "github.com"
	defaultAPIURL    = "https://api." + githubHost
	branchRefPrefix  = "refs/heads/"
	lineStart        = "line-start"
	lineStatus       = "line-status"

	repositoryPattern = `^(?:https://(?:[^/@]+@)?|(?:ssh://)?git@)(?:ssh\.)?github\.com(?::\d+)?[:/]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`
)

var (
	dispatchTriggerRe = regexp.MustCompile(`^ {2}workflow_dispatch:`)
	repositoryRe      = regexp.MustCompile(repositoryPattern)
)

type tokenSource func(ctx context.Context) (string, error)

type line struct {
	client *client
	branch string
	sha    string
	decls  *declarations
}

type lineCheck struct {
	file string
	name string
	run  *workflowRun
}

func runLine(
	ctx context.Context, command string, git gitRunner, token tokenSource, c clock, apiURL string,
) error {
	l, err := openLine(ctx, git, token, c, apiURL)
	if err != nil {
		return err
	}
	if command == lineStart {
		return l.start(ctx)
	}
	return l.status(ctx)
}

func ghToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", githubHost).Output()
	if err != nil {
		return "", &detailError{errLogin, err.Error()}
	}
	return strings.TrimSpace(string(out)), nil
}

func openLine(ctx context.Context, git gitRunner, token tokenSource, c clock, apiURL string) (*line, error) {
	branch, sha, err := lineTip(ctx, git)
	if err != nil {
		return nil, err
	}
	decls, err := declarationsAt(ctx, git, sha)
	if err != nil {
		return nil, err
	}
	if decls == nil {
		return nil, &detailError{errNoDeclaration, declarationFile}
	}
	api, err := openClient(ctx, git, token, c, apiURL)
	if err != nil {
		return nil, err
	}
	return &line{client: api, branch: branch, sha: sha, decls: decls}, nil
}

// openClient は、origin のリポジトリを gh の認証で読む client を返します。
func openClient(ctx context.Context, git gitRunner, token tokenSource, c clock, apiURL string) (*client, error) {
	remote, err := git(ctx, "remote", "get-url", "origin")
	if err != nil {
		return nil, err
	}
	repository := repositoryRe.FindStringSubmatch(strings.TrimSpace(remote))
	if repository == nil {
		return nil, errRepository
	}
	secret, err := token(ctx)
	if err != nil {
		return nil, err
	}
	return &client{
		http: &http.Client{Timeout: requestTimeout}, clock: c, deadline: c.now().Add(lineLimit),
		apiURL: apiURL, graphqlURL: apiURL + "/graphql", repository: repository[1], token: secret,
	}, nil
}

func lineTip(ctx context.Context, git gitRunner) (string, string, error) {
	ref, err := git(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return "", "", err
	}
	ref = strings.TrimSpace(ref)
	branch := strings.TrimPrefix(ref, branchRefPrefix)
	head, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	head = strings.TrimSpace(head)
	tip, err := remoteTip(ctx, git, ref)
	if err != nil {
		return "", "", err
	}
	if tip != head {
		return "", "", &detailError{errNotAtTip, branch + ": " + head + " != " + cmp.Or(tip, "origin に無し")}
	}
	return branch, head, nil
}

// remoteTip は、origin の ref の先端を返します。ref が無ければ空です。
func remoteTip(ctx context.Context, git gitRunner, ref string) (string, error) {
	listed, err := git(ctx, "ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	tip := ""
	for row := range strings.Lines(listed) {
		if sha, name, _ := strings.Cut(strings.TrimSpace(row), "\t"); name == ref {
			tip = sha
		}
	}
	return tip, nil
}

func (l *line) start(ctx context.Context) error {
	checks, err := l.checks(ctx)
	if err != nil {
		return err
	}
	var pending []lineCheck
	for _, check := range checks {
		if check.settled() {
			log.Printf("%s", check.row())
			continue
		}
		pending = append(pending, check)
	}
	started, problems := l.dispatch(ctx, pending)
	log.Printf("%s の %s で %d 本を起こしました。結果は make line-checks で見ます", l.branch, l.sha, started)
	if len(problems) > 0 {
		return problems
	}
	return nil
}

// dispatch は検査を順に起こし、起こせた数を返します。
// 回数の制限のように、待てば通る失敗に当たると、残りを起こさずに名指しして返します。
func (l *line) dispatch(ctx context.Context, pending []lineCheck) (int, problemsError) {
	var problems problemsError
	started := 0
	for i, check := range pending {
		rest := pending[i+1:]
		wait, err := l.client.dispatch(ctx, check.file, l.branch)
		if err == nil {
			started++
			log.Printf("🚀 %s: 起こしました", label(check.name))
			if len(rest) > 0 {
				err = l.client.pause(wait)
			}
		}
		if err != nil {
			problems = append(problems, &detailError{err, label(check.name)})
		}
		if err != nil && wait >= 0 && len(rest) > 0 {
			return started, append(problems, &detailError{errNotStarted, joinNames(rest)})
		}
		l.client.clock.sleep(dispatchInterval)
	}
	return started, problems
}

func (l *line) status(ctx context.Context) error {
	checks, err := l.checks(ctx)
	if err != nil {
		return err
	}
	log.Printf("%s の %s", l.branch, l.sha)
	for _, file := range l.decls.names {
		if check := l.decls.checks[file]; check.skipUnfilteredRun != "" {
			log.Printf("⏭️ %s: 対象外（%s）", label(check.name), label(check.skipUnfilteredRun))
		}
	}
	var unready []lineCheck
	for _, check := range checks {
		log.Printf("%s", check.row())
		if !check.succeeded() {
			unready = append(unready, check)
		}
	}
	if len(unready) > 0 {
		return &detailError{errLineNotReady, joinNames(unready)}
	}
	log.Printf("✅ 検査 %d 本の成功を確認しました", len(checks))
	return nil
}

func joinNames(checks []lineCheck) string {
	names := make([]string, 0, len(checks))
	for _, check := range checks {
		names = append(names, label(check.name))
	}
	return strings.Join(names, ", ")
}

func (l *line) checks(ctx context.Context) ([]lineCheck, error) {
	runs, err := l.client.dispatchedRuns(ctx, l.sha)
	if err != nil {
		return nil, err
	}
	latest := map[string]*workflowRun{}
	for i, run := range runs {
		if seen := latest[run.file()]; seen == nil || seen.RunNumber < run.RunNumber {
			latest[run.file()] = &runs[i]
		}
	}
	var checks []lineCheck
	for _, file := range l.decls.names {
		if check := l.decls.checks[file]; check.skipUnfilteredRun == "" {
			checks = append(checks, lineCheck{file: file, name: check.name, run: latest[file]})
		}
	}
	if len(checks) == 0 {
		return nil, errNoLineCheck
	}
	return checks, nil
}

func (c lineCheck) succeeded() bool {
	return c.run != nil && c.run.Status == statusCompleted && c.run.Conclusion == conclusionSuccess
}

func (c lineCheck) settled() bool {
	return c.succeeded() || c.run != nil && c.run.Status != statusCompleted
}

func (c lineCheck) row() string {
	name := label(c.name)
	switch {
	case c.run == nil:
		return "➖ " + name + ": まだ起こしていません"
	case c.run.Status != statusCompleted:
		return "⏳ " + name + ": 終わっていません " + c.run.HTMLURL
	case c.succeeded():
		return "✅ " + name + ": 成功 " + c.run.HTMLURL
	default:
		return "❌ " + name + ": " + c.run.Conclusion + " " + c.run.HTMLURL
	}
}

func (d *declarations) undispatchable(workflows []workflow) []error {
	var problems []error
	for _, w := range workflows {
		if check := d.checks[w.name]; check != nil && check.skipUnfilteredRun == "" && !w.dispatchable() {
			problems = append(problems, &detailError{errNotDispatchable, w.name})
		}
	}
	return problems
}

func (w workflow) dispatchable() bool {
	on, found := w.block("on")
	return found && slices.ContainsFunc(w.lines[on.start:on.end], dispatchTriggerRe.MatchString)
}

// dispatch は workflow を 1 回だけ起こし、attempt と同じ待ち時間を返します。
// 応答を受け取れなくても起動していることがあるため、やり直しません。
func (c *client) dispatch(ctx context.Context, file, branch string) (time.Duration, error) {
	payload, err := json.Marshal(map[string]string{"ref": branch})
	if err != nil {
		return -1, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/dispatches", c.apiURL, c.repository, url.PathEscape(file))
	return c.attempt(ctx, http.MethodPost, endpoint, payload, nil)
}
