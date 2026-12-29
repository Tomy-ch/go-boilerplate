package sqlaudit

import (
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	envCommit       = "SQLAUDIT_COMMIT"
	envTree         = "SQLAUDIT_TREE"
	envParents      = "SQLAUDIT_PARENTS"
	envGitHubSHA    = "GITHUB_SHA"
	envGitHubRunID  = "GITHUB_RUN_ID"
	envGitHubReruns = "GITHUB_RUN_ATTEMPT"
)

var (
	// ErrInvalidSource は、監査を走らせたコードが環境から分からないことを示します。
	ErrInvalidSource = xerrors.New("invalid audit source")

	objectIDPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Source は、監査を走らせたコードと run です。RunID と RunAttempt は、GitHub Actions の外では空です。
type Source struct {
	Commit     string   `json:"commit"`
	Tree       string   `json:"tree"`
	Parents    []string `json:"parents"`
	RunID      string   `json:"runId,omitempty"`
	RunAttempt string   `json:"runAttempt,omitempty"`
}

func sourceOf(getenv func(string) string) (Source, error) {
	s := Source{
		Commit: getenv(envCommit), Tree: getenv(envTree), Parents: strings.Fields(getenv(envParents)),
		RunID: getenv(envGitHubRunID), RunAttempt: getenv(envGitHubReruns),
	}
	for _, id := range append([]string{s.Commit, s.Tree}, s.Parents...) {
		if !objectIDPattern.MatchString(id) {
			return Source{}, xerrors.Wrap(ErrInvalidSource, "malformed object id")
		}
	}
	if sha := getenv(envGitHubSHA); sha != "" && sha != s.Commit {
		return Source{}, xerrors.Wrap(ErrInvalidSource, "checked out commit differs from "+envGitHubSHA)
	}
	return s, nil
}

func verifySource(source Source, records []Record) []Violation {
	var found []Violation
	for _, r := range records {
		if r.Commit != source.Commit {
			found = append(found, Violation{Reason: ReasonCommit})
		}
	}
	return found
}
