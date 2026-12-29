package sqlaudit

import (
	"maps"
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
	// ErrInvalidSource は、監査を走らせたコードか run を示す環境の値が、正しくないことを示します。
	ErrInvalidSource = xerrors.New("invalid audit source")

	objectIDPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	runPattern      = regexp.MustCompile(`^[0-9]*$`)
)

// Source は、監査を走らせたコードと run です。RunID と RunAttempt は、環境に無ければ空です。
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
	if !runPattern.MatchString(s.RunID) || !runPattern.MatchString(s.RunAttempt) {
		return Source{}, xerrors.Wrap(ErrInvalidSource, "malformed run")
	}
	if sha := getenv(envGitHubSHA); sha != "" && sha != s.Commit {
		return Source{}, xerrors.Wrap(ErrInvalidSource, "checked out commit differs from "+envGitHubSHA)
	}
	return s, nil
}

func verifySource(spec Spec, source Source, records []Record) []Violation {
	known := map[string]Violation{}
	for _, c := range spec.Cases {
		for _, sub := range c.SubCases {
			known[recordID(c.ID, sub.ID)] = Violation{CaseID: c.ID, SubCaseID: sub.ID}
		}
	}
	var found []Violation
	for _, r := range records {
		v := known[recordID(r.CaseID, r.SubCaseID)]
		if r.Commit != source.Commit {
			v.Reason = ReasonCommit
			found = append(found, v)
		}
		if !maps.Equal(r.Versions, spec.FixedVersions) {
			v.Reason = ReasonVersions
			found = append(found, v)
		}
	}
	return found
}
