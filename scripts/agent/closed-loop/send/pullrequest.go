package send

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const pullRequestLimit = 100

var (
	errPullRequests = xerrors.New("PR 一覧の形式が不正です")
	errTooMany      = xerrors.New("PR の一覧が上限に達しています")
)

// pullRequest は、窓と結び付けうる PR です。
type pullRequest struct {
	number    int
	createdAt time.Time
	// closedAt は、開いていれば nil です。
	closedAt *time.Time
}

// pullRequestRow は、gh の PR の一覧の 1 行です。
type pullRequestRow struct {
	Number            int             `json:"number"`
	HeadRefName       *string         `json:"headRefName"`
	IsCrossRepository *bool           `json:"isCrossRepository"`
	CreatedAt         *time.Time      `json:"createdAt"`
	ClosedAt          json.RawMessage `json:"closedAt"`
}

// attribute は、窓の作業のブランチの PR を 1 つに決めます。決められなければ nil と理由です。照会の失敗は、理由を
// Missing にするだけで、送出を止めません。
func attribute(w window.Window, closedAt int64, gh origin.Command) (*int, issue.Attribution) {
	started, ok := workStarted(w)
	if w.Branch == "" || !ok || started > closedAt {
		return nil, issue.Missing
	}

	pulls, err := pullRequests(w.Branch, gh)
	if err != nil {
		return nil, issue.Missing
	}

	var matched []int

	for _, pull := range pulls {
		belongs, err := pull.belongs(time.Unix(started, 0), time.Unix(closedAt, 0), w.WorkCommits, gh)
		if err != nil {
			return nil, issue.Missing
		}

		if belongs {
			matched = append(matched, pull.number)
		}
	}

	switch len(matched) {
	case 0:
		return nil, issue.Missing
	case 1:
		return &matched[0], ""
	default:
		return nil, issue.Ambiguous
	}
}

// belongs は、started から closed まで作業した窓の PR とみなすかどうかを返します。窓を閉じた後に作られた PR は、
// commits のどれかを含むときだけ窓のものとします。
func (p pullRequest) belongs(started, closed time.Time, commits []string, gh origin.Command) (bool, error) {
	if p.closedAt != nil && p.closedAt.Before(started) {
		return false, nil
	}

	if p.createdAt.After(closed) {
		return includesAny(p.number, commits, gh)
	}

	return true, nil
}

// workStarted は、開始と終了のほかの、最初の打刻です。
func workStarted(w window.Window) (int64, bool) {
	first, found := int64(math.MaxInt64), false

	for mark, times := range w.Marks {
		if mark == window.Opened || mark == window.Closed {
			continue
		}

		for _, at := range times {
			first, found = min(first, at), true
		}
	}

	return first, found
}

// pullRequests は、このリポジトリのブランチ branch の PR を返します。上限に達した一覧は、残りがありうるので失敗とします。
func pullRequests(branch string, gh origin.Command) ([]pullRequest, error) {
	out, err := gh("pr", "list", "--head="+branch, "--state", "all", "--limit", strconv.Itoa(pullRequestLimit),
		"--json", "number,headRefName,isCrossRepository,createdAt,closedAt")
	if err != nil {
		return nil, err
	}

	var rows []pullRequestRow

	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, xerrors.Wrap(errPullRequests, err.Error())
	}

	if rows == nil {
		return nil, errPullRequests
	}

	if len(rows) >= pullRequestLimit {
		return nil, errTooMany
	}

	var pulls []pullRequest

	for _, row := range rows {
		if row.HeadRefName == nil || row.IsCrossRepository == nil {
			return nil, errPullRequests
		}

		if *row.IsCrossRepository || *row.HeadRefName != branch {
			continue
		}

		pull, err := row.pullRequest()
		if err != nil {
			return nil, err
		}

		pulls = append(pulls, pull)
	}

	return pulls, nil
}

func (r pullRequestRow) pullRequest() (pullRequest, error) {
	var closedAt *time.Time

	if err := json.Unmarshal(r.ClosedAt, &closedAt); err != nil {
		return pullRequest{}, xerrors.Wrap(errPullRequests, err.Error())
	}

	if !validNumber(r.Number) || r.CreatedAt == nil || (closedAt != nil && closedAt.Before(*r.CreatedAt)) {
		return pullRequest{}, errPullRequests
	}

	return pullRequest{number: r.Number, createdAt: *r.CreatedAt, closedAt: closedAt}, nil
}

// includesAny は、PR が commits のどれかを含むかどうかを返します。
func includesAny(number int, commits []string, gh origin.Command) (bool, error) {
	if len(commits) == 0 {
		return false, nil
	}

	out, err := gh("pr", "view", strconv.Itoa(number), "--json", "commits")
	if err != nil {
		return false, err
	}

	var view struct {
		Commits []json.RawMessage `json:"commits"`
	}

	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return false, xerrors.Wrap(errPullRequests, err.Error())
	}

	for _, raw := range view.Commits {
		var commit struct {
			OID string `json:"oid"`
		}

		if json.Unmarshal(raw, &commit) == nil && slices.Contains(commits, commit.OID) {
			return true, nil
		}
	}

	return false, nil
}
