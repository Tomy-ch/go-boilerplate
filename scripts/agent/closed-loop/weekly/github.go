// Package weekly は、Feedback Issue を期間で集計し、関心ごとの統合 Issue へ畳みます。
package weekly

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
)

const (
	integrationLabel = "feedback-integration"
	// rolledUpReason は、畳んだ元 Issue を閉じる理由です。着地を表す completed と区別します。
	rolledUpReason = "duplicate"
	stateClosed    = "closed"
)

var (
	errIssueList   = xerrors.New("Issue 一覧の形式が不正です")
	errPullRequest = xerrors.New("PR 一覧の形式が不正です")
	errSource      = xerrors.New("元 Issue の形式が不正です")
	errCreatedURL  = xerrors.New("統合 Issue の URL が現在のリポジトリの Issue を指していません")
)

// GitHub は、origin のリポジトリの Issue を読み書きし、PR の時刻を読みます。
type GitHub struct {
	runner exec.Runner
	dir    string
	host   string
	slug   string
	url    string
}

// Issue は、Issue の一覧の 1 件です。
type Issue struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	State       string     `json:"state"`
	StateReason string     `json:"state_reason"` //nolint:tagliatelle // GitHub の API の名前
	CreatedAt   time.Time  `json:"created_at"`   //nolint:tagliatelle // GitHub の API の名前
	ClosedAt    *time.Time `json:"closed_at"`    //nolint:tagliatelle // GitHub の API の名前
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest json.RawMessage `json:"pull_request"` //nolint:tagliatelle // GitHub の API の名前
}

// PullRequest は、PR の作成と merge の epoch 秒です。MergedAt は、merge されていなければ nil です。
type PullRequest struct {
	CreatedAt int64
	MergedAt  *int64
}

// remoteSource は、元 Issue のいまの状態です。
type remoteSource struct {
	closed   bool
	comments []string
}

// Connect は、git が読む origin のリポジトリにつなぎます。gh は root で動かします。
func Connect(ctx context.Context, git origin.Command, runner exec.Runner, root string) (GitHub, error) {
	repository, err := origin.View(git, func(args ...string) (string, error) {
		out, err := runner.Output(ctx, root, nil, "gh", args)

		return string(out), err
	})
	if err != nil {
		return GitHub{}, err
	}

	return GitHub{
		runner: runner, dir: root,
		host: repository.Host, slug: strings.TrimPrefix(repository.Path, "/"), url: repository.String(),
	}, nil
}

// Feedback は、開いたものも閉じたものも含めて、Feedback Issue をすべて返します。
func (g GitHub) Feedback(ctx context.Context) ([]Issue, error) {
	return g.issues(ctx, "labels=feedback&sort=created&direction=asc")
}

// Integrations は、開いたものも閉じたものも含めて、統合 Issue をすべて返します。
func (g GitHub) Integrations(ctx context.Context) ([]Issue, error) {
	return g.issues(ctx, "labels="+url.QueryEscape(integrationLabel))
}

// WorkerObservations は、専用 Issue の観測を窓 ID ごとに返します。専用 Issue が無ければ nil を返します。
func (g GitHub) WorkerObservations(ctx context.Context) (map[string]issue.Observation, error) {
	_, observations, err := issue.WorkerSink(func(args ...string) (string, error) {
		return g.api(ctx, args...)
	}, g.slug)

	return observations, err
}

// PullRequests は、PR の番号から時刻への対応を返します。
func (g GitHub) PullRequests(ctx context.Context) (map[int]PullRequest, error) {
	out, err := g.api(ctx, "--jq", ".[] | {number, created_at, merged_at}", "repos/"+g.slug+"/pulls?state=all&per_page=100")
	if err != nil {
		return nil, err
	}

	pulls := map[int]PullRequest{}

	for rows := json.NewDecoder(strings.NewReader(out)); ; {
		var row struct {
			Number    int        `json:"number"`
			CreatedAt *time.Time `json:"created_at"` //nolint:tagliatelle // GitHub の API の名前
			MergedAt  *time.Time `json:"merged_at"`  //nolint:tagliatelle // GitHub の API の名前
		}

		err := rows.Decode(&row)
		if xerrors.Is(err, io.EOF) {
			return pulls, nil
		}

		if err != nil {
			return nil, xerrors.Wrap(errPullRequest, err.Error())
		}

		if row.CreatedAt == nil {
			return nil, xerrors.Wrap(errPullRequest, "#"+strconv.Itoa(row.Number)+" の作成時刻がありません")
		}

		pulls[row.Number] = PullRequest{CreatedAt: row.CreatedAt.Unix(), MergedAt: epoch(row.MergedAt)}
	}
}

func (g GitHub) issues(ctx context.Context, query string) ([]Issue, error) {
	out, err := g.api(ctx, "--slurp", "repos/"+g.slug+"/issues?state=all&"+query+"&per_page=100")
	if err != nil {
		return nil, err
	}

	rows, err := parseRows(out)
	if err != nil {
		return nil, err
	}

	issues, at := []Issue{}, map[int]int{}

	for _, item := range rows {
		if len(item.PullRequest) > 0 {
			continue
		}

		if i, seen := at[item.Number]; seen {
			issues[i] = item

			continue
		}

		at[item.Number] = len(issues)
		issues = append(issues, item)
	}

	return issues, nil
}

// parseRows は、gh の --slurp の出力を受け取ります。
func parseRows(output string) ([]Issue, error) {
	var pages [][]Issue
	if err := json.Unmarshal([]byte(output), &pages); err != nil {
		return nil, xerrors.Wrap(errIssueList, err.Error())
	}

	if pages == nil || slices.ContainsFunc(pages, func(page []Issue) bool { return page == nil }) {
		return nil, errIssueList
	}

	rows := slices.Concat(pages...)
	if slices.ContainsFunc(rows, func(item Issue) bool { return item.Number <= 0 || item.CreatedAt.IsZero() }) {
		return nil, errIssueList
	}

	return rows, nil
}

func (g GitHub) create(ctx context.Context, title, body string, kinds []issue.Kind) (int, error) {
	lead := []string{"--title", title, "--body", body, "--label", integrationLabel}
	args := append(make([]string, 0, len(lead)+len(kinds)+len(kinds)), lead...)

	for _, kind := range kinds {
		args = append(args, "--label", kind.Label())
	}

	out, err := g.issue(ctx, "create", args...)
	if err != nil {
		return 0, err
	}

	suffix, found := strings.CutPrefix(strings.TrimSpace(out), g.url+"/issues/")

	number, err := strconv.Atoi(suffix)
	if !found || err != nil || number <= 0 {
		return 0, errCreatedURL
	}

	return number, nil
}

func (g GitHub) read(ctx context.Context, number int) (remoteSource, error) {
	out, err := g.issue(ctx, "view", strconv.Itoa(number), "--json", "state,comments")
	if err != nil {
		return remoteSource{}, err
	}

	var view struct {
		State    string `json:"state"`
		Comments []struct {
			Body *string `json:"body"`
		} `json:"comments"`
	}

	err = json.Unmarshal([]byte(out), &view)
	if err != nil || (view.State != "OPEN" && view.State != "CLOSED") || view.Comments == nil {
		return remoteSource{}, errSource
	}

	source := remoteSource{closed: view.State == "CLOSED"}

	for _, comment := range view.Comments {
		if comment.Body == nil {
			return remoteSource{}, errSource
		}

		source.comments = append(source.comments, *comment.Body)
	}

	return source, nil
}

func (g GitHub) comment(ctx context.Context, number int, body string) error {
	_, err := g.issue(ctx, "comment", strconv.Itoa(number), "--body", body)

	return err
}

func (g GitHub) close(ctx context.Context, number int) error {
	_, err := g.issue(ctx, "close", strconv.Itoa(number), "--reason", rolledUpReason)

	return err
}

func (g GitHub) api(ctx context.Context, args ...string) (string, error) {
	return g.gh(ctx, append([]string{"api", "--hostname", g.host, "--paginate"}, args...))
}

func (g GitHub) issue(ctx context.Context, action string, args ...string) (string, error) {
	return g.gh(ctx, append([]string{"issue", action, "--repo", g.host + "/" + g.slug}, args...))
}

func (g GitHub) gh(ctx context.Context, args []string) (string, error) {
	out, err := g.runner.Output(ctx, g.dir, nil, "gh", args)

	return string(out), xerrors.Wrap(err, "gh "+args[0]+" に失敗しました")
}

// kinds は、ラベルが表す分類です。
func (i Issue) kinds() []issue.Kind {
	labels := make([]string, 0, len(i.Labels))
	for _, label := range i.Labels {
		labels = append(labels, label.Name)
	}

	return issue.KindsOf(labels)
}

func epoch(t *time.Time) *int64 {
	if t == nil {
		return nil
	}

	return new(t.Unix())
}
