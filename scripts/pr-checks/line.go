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
	defaultAPIURL    = "https://api.github.com"
	branchRefPrefix  = "refs/heads/"
)

var (
	dispatchTriggerRe = regexp.MustCompile(`^ {2}workflow_dispatch:`)
	repositoryRe      = regexp.MustCompile(`[:/]([^/:\s]+/[^/:\s]+?)(?:\.git)?/?$`)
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

func ghToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err != nil {
		return "", &detailError{errToken, err.Error()}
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
	remote, err := git(ctx, "remote", "get-url", "origin")
	if err != nil {
		return nil, err
	}
	repository := repositoryRe.FindStringSubmatch(strings.TrimSpace(remote))
	if repository == nil {
		return nil, &detailError{errRepository, strings.TrimSpace(remote)}
	}
	secret, err := token(ctx)
	if err != nil {
		return nil, err
	}
	return &line{
		client: &client{
			http: &http.Client{Timeout: requestTimeout}, clock: c, deadline: c.now().Add(lineLimit),
			apiURL: apiURL, repository: repository[1], token: secret,
		},
		branch: branch, sha: sha, decls: decls,
	}, nil
}

func lineTip(ctx context.Context, git gitRunner) (string, string, error) {
	branch, err := git(ctx, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", "", err
	}
	branch = strings.TrimSpace(branch)
	head, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	head = strings.TrimSpace(head)
	listed, err := git(ctx, "ls-remote", "origin", branchRefPrefix+branch)
	if err != nil {
		return "", "", err
	}
	tip, _, _ := strings.Cut(listed, "\t")
	if tip != head {
		return "", "", &detailError{errNotAtTip, branch + ": " + head + " != " + cmp.Or(tip, "origin に無し")}
	}
	return branch, head, nil
}

func (l *line) start(ctx context.Context) error {
	checks, err := l.checks(ctx)
	if err != nil {
		return err
	}
	var problems problemsError
	started := 0
	for _, check := range checks {
		if check.settled() {
			log.Printf("%s", check.row())
			continue
		}
		if err := l.client.dispatch(ctx, check.file, l.branch); err != nil {
			problems = append(problems, &detailError{err, check.name})
		} else {
			started++
			log.Printf("🚀 %s: 起こしました", check.name)
		}
		l.client.clock.sleep(dispatchInterval)
	}
	log.Printf("%s の %s で %d 本を起こしました。結果は make line-checks で見ます", l.branch, l.sha, started)
	if len(problems) > 0 {
		return problems
	}
	return nil
}

func (l *line) status(ctx context.Context) error {
	checks, err := l.checks(ctx)
	if err != nil {
		return err
	}
	log.Printf("%s の %s", l.branch, l.sha)
	var unready []string
	for _, check := range checks {
		log.Printf("%s", check.row())
		if !check.succeeded() {
			unready = append(unready, check.name)
		}
	}
	if len(unready) > 0 {
		return &detailError{errLineNotReady, strings.Join(unready, ", ")}
	}
	log.Printf("✅ 検査 %d 本の成功を確認しました", len(checks))
	return nil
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
	return checks, nil
}

func (c lineCheck) succeeded() bool {
	return c.run != nil && c.run.Status == statusCompleted && c.run.Conclusion == conclusionSuccess
}

func (c lineCheck) settled() bool {
	return c.succeeded() || c.run != nil && c.run.Status != statusCompleted
}

func (c lineCheck) row() string {
	switch {
	case c.run == nil:
		return "➖ " + c.name + ": まだ起こしていません"
	case c.run.Status != statusCompleted:
		return "⏳ " + c.name + ": 終わっていません " + c.run.HTMLURL
	case c.succeeded():
		return "✅ " + c.name + ": 成功 " + c.run.HTMLURL
	default:
		return "❌ " + c.name + ": " + c.run.Conclusion + " " + c.run.HTMLURL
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

// dispatch は workflow を 1 回だけ起こします。応答を受け取れなくても起動していることがあるため、やり直しません。
func (c *client) dispatch(ctx context.Context, file, branch string) error {
	payload, err := json.Marshal(map[string]string{"ref": branch})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/dispatches", c.apiURL, c.repository, url.PathEscape(file))
	_, err = c.attempt(ctx, http.MethodPost, endpoint, payload, &struct{}{})
	return err
}
