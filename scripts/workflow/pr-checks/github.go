package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

const (
	pageSize          = 100
	maxAttempts       = 3
	retryDelay        = 20 * time.Second
	rateLimitReserve  = 100
	statusCompleted   = "completed"
	conclusionSuccess = "success"
)

const pullRequestQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      headRefOid
      createdAt
      timelineItems(last: 100, itemTypes: [BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT]) {
        nodes {
          ... on BaseRefChangedEvent { createdAt from: previousRefName to: currentRefName }
          ... on AutomaticBaseChangeSucceededEvent { createdAt from: oldBase to: newBase }
        }
      }
    }
  }
}`

const pullRequestHistoryQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      headRefOid
      createdAt
      timelineItems(last: 100, itemTypes: [BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT, REOPENED_EVENT]) {
        nodes {
          ... on BaseRefChangedEvent { createdAt from: previousRefName to: currentRefName }
          ... on AutomaticBaseChangeSucceededEvent { createdAt from: oldBase to: newBase }
          ... on ReopenedEvent { createdAt }
        }
      }
    }
  }
}`

type clock struct {
	now   func() time.Time
	sleep func(time.Duration)
}

type client struct {
	http       *http.Client
	clock      clock
	deadline   time.Time
	apiURL     string
	graphqlURL string
	repository string
	token      string
}

type workflowRun struct {
	ID             int64     `json:"id"`
	RunNumber      int64     `json:"run_number"`    //nolint:tagliatelle // GitHub API の項目名
	RunAttempt     int       `json:"run_attempt"`   //nolint:tagliatelle // GitHub API の項目名
	Title          string    `json:"display_title"` //nolint:tagliatelle // GitHub API の項目名
	Path           string    `json:"path"`
	Status         string    `json:"status"`
	Conclusion     string    `json:"conclusion"`
	HTMLURL        string    `json:"html_url"`    //nolint:tagliatelle // GitHub API の項目名
	HeadBranch     string    `json:"head_branch"` //nolint:tagliatelle // GitHub API の項目名
	CreatedAt      time.Time `json:"created_at"`  //nolint:tagliatelle // GitHub API の項目名
	HeadRepository struct {
		ID int64 `json:"id"`
	} `json:"head_repository"` //nolint:tagliatelle // GitHub API の項目名
}

type workflowJob struct {
	Name       string         `json:"name"`
	Conclusion string         `json:"conclusion"`
	Steps      []workflowStep `json:"steps"`
}

type workflowStep struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
}

type baseChange struct {
	CreatedAt time.Time `json:"createdAt"`
	From      string    `json:"from"`
	To        string    `json:"to"`
}

type pullRequestState struct {
	HeadSHA   string    `json:"headRefOid"`
	CreatedAt time.Time `json:"createdAt"`
	Timeline  struct {
		Changes []baseChange `json:"nodes"`
	} `json:"timelineItems"`
}

func (c *client) workflowRuns(ctx context.Context, headSHA string) ([]workflowRun, error) {
	return c.settledRuns(ctx, "pull_request", headSHA)
}

func (c *client) dispatchedRuns(ctx context.Context, headSHA string) ([]workflowRun, error) {
	return c.settledRuns(ctx, dispatchEvent, headSHA)
}

// settledRuns は、head の、指定したイベントの run をすべて返します。
// ページを読む間に run が増えると一覧がずれるため読み直し、maxAttempts 回でそろわなければエラーを返します。
func (c *client) settledRuns(ctx context.Context, event, headSHA string) ([]workflowRun, error) {
	for attempt := 1; ; attempt++ {
		runs, total, err := c.listRuns(ctx, event, headSHA)
		if err != nil {
			return nil, err
		}
		err = inspectRuns(runs, total)
		if err == nil || attempt == maxAttempts {
			return runs, err
		}
		if err := c.pause(retryDelay); err != nil {
			return nil, err
		}
	}
}

func (c *client) listRuns(ctx context.Context, event, headSHA string) ([]workflowRun, int, error) {
	var runs []workflowRun
	for page := 1; ; page++ {
		query := url.Values{
			"event": {event}, "head_sha": {headSHA},
			"per_page": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)},
		}
		var body struct {
			Total int           `json:"total_count"`   //nolint:tagliatelle // GitHub API の項目名
			Runs  []workflowRun `json:"workflow_runs"` //nolint:tagliatelle // GitHub API の項目名
		}
		endpoint := c.apiURL + "/repos/" + c.repository + "/actions/runs?" + query.Encode()
		if err := c.call(ctx, http.MethodGet, endpoint, nil, &body); err != nil {
			return nil, 0, err
		}
		runs = append(runs, body.Runs...)
		if len(body.Runs) < pageSize {
			return runs, body.Total, nil
		}
	}
}

func inspectRuns(runs []workflowRun, total int) error {
	if len(runs) != total {
		return &detailError{errRunList, fmt.Sprintf("総数 %d、読めた件数 %d", total, len(runs))}
	}
	seen := map[int64]bool{}
	for _, run := range runs {
		if run.ID == 0 || run.Path == "" || run.Status == "" || run.CreatedAt.IsZero() {
			return &detailError{errRunList, fmt.Sprintf("run %d に欠けた値があります", run.ID)}
		}
		if seen[run.ID] {
			return &detailError{errRunList, fmt.Sprintf("run %d が重複しています", run.ID)}
		}
		seen[run.ID] = true
	}
	return nil
}

func (c *client) jobs(ctx context.Context, run workflowRun) ([]workflowJob, error) {
	var jobs []workflowJob
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=%d&page=%d",
			c.apiURL, c.repository, run.ID, run.RunAttempt, pageSize, page)
		var body struct {
			Jobs []workflowJob `json:"jobs"`
		}
		if err := c.call(ctx, http.MethodGet, endpoint, nil, &body); err != nil {
			return nil, err
		}
		jobs = append(jobs, body.Jobs...)
		if len(body.Jobs) < pageSize {
			return jobs, nil
		}
	}
}

func (c *client) pullRequest(ctx context.Context, owner, name string, number int) (pullRequestState, error) {
	return c.queryPullRequest(ctx, pullRequestQuery, owner, name, number)
}

func (c *client) queryPullRequest(ctx context.Context, query, owner, name string, number int) (pullRequestState, error) {
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": map[string]any{"owner": owner, "name": name, "number": number},
	})
	if err != nil {
		return pullRequestState{}, err
	}
	var body struct {
		Data struct {
			Repository struct {
				PullRequest *pullRequestState `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.call(ctx, http.MethodPost, c.graphqlURL, payload, &body); err != nil {
		return pullRequestState{}, err
	}
	if len(body.Errors) > 0 {
		return pullRequestState{}, &detailError{errAPI, body.Errors[0].Message}
	}
	if body.Data.Repository.PullRequest == nil {
		return pullRequestState{}, &detailError{errAPI, "pull request がありません"}
	}
	if slices.ContainsFunc(body.Data.Repository.PullRequest.Timeline.Changes, func(change baseChange) bool { return change.CreatedAt.IsZero() }) {
		return pullRequestState{}, &detailError{errAPI, "base の変更の時刻がありません"}
	}
	return *body.Data.Repository.PullRequest, nil
}

func (c *client) call(ctx context.Context, method, endpoint string, payload []byte, target any) error {
	var last error
	for attempt := 1; ; attempt++ {
		wait, err := c.attempt(ctx, method, endpoint, payload, target)
		if err == nil {
			return c.pause(wait)
		}
		last = err
		if wait < 0 || attempt == maxAttempts {
			return last
		}
		if err := c.pause(wait); err != nil {
			return err
		}
	}
}

// attempt は 1 回だけ問い合わせ、次の問い合わせまでに空ける時間を返します。
// 失敗と負の時間を同時に返したときは、やり直しても結果が変わりません。
// target が nil なら応答の本文を解釈せず、本文の無い成功も受け入れます。
func (c *client) attempt(
	ctx context.Context, method, endpoint string, payload []byte, target any,
) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return -1, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := c.http.Do(req)
	if err != nil {
		return retryDelay, err
	}
	defer res.Body.Close() //nolint:errcheck // 読み取り専用の応答で、閉じる失敗から回復する手段が無い
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return retryDelay, err
	}

	wait := c.requiredWait(res.Header)
	if target == nil && (res.StatusCode == http.StatusOK || res.StatusCode == http.StatusNoContent) {
		return wait, nil
	}
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, target); err != nil {
			return -1, err
		}
		return wait, nil
	}
	failure := &detailError{errAPI, method + " " + req.URL.Path + ": " + res.Status}
	switch {
	case wait > 0:
		return wait, failure
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode >= http.StatusInternalServerError:
		return retryDelay, failure
	default:
		return -1, failure
	}
}

func (c *client) requiredWait(header http.Header) time.Duration {
	if seconds, err := strconv.Atoi(header.Get("Retry-After")); err == nil {
		return time.Duration(seconds) * time.Second
	}
	remaining, err := strconv.Atoi(header.Get("X-Ratelimit-Remaining"))
	if err != nil || remaining >= rateLimitReserve {
		return 0
	}
	reset, err := strconv.ParseInt(header.Get("X-Ratelimit-Reset"), 10, 64)
	if err != nil {
		return 0
	}
	return max(time.Unix(reset, 0).Sub(c.clock.now()), 0)
}

func (c *client) pause(wait time.Duration) error {
	if wait <= 0 {
		return nil
	}
	if c.clock.now().Add(wait).After(c.deadline) {
		return &detailError{errRateLimit, wait.String()}
	}
	c.clock.sleep(wait)
	return nil
}
