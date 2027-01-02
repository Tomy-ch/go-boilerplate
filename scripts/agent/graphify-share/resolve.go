package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	graphifyPullRequestLimit = 100
	graphifyBranchRefPrefix  = "refs/heads/"
)

var (
	graphifyOriginPattern = regexp.MustCompile(
		`^(?i:https://github\.com/|git@github\.com:|ssh://git@github\.com(?::22)?/|ssh://git@ssh\.github\.com:443/)` +
			`([a-zA-Z0-9-]+)/([a-zA-Z0-9_.-]+)/?$`,
	)
	errGraphifyOrigin     = xerrors.New("origin に通常の GitHub リポジトリ URL が設定されていません")
	errGraphifyBranch     = xerrors.New("公開対象の作業ベースが見つかりません")
	errGraphifyBranchGit  = xerrors.New("Git のブランチ情報を読み取れません")
	errGraphifyBranchName = xerrors.New("無効なブランチ名です")
	errGraphifyOverride   = xerrors.New("公開ブランチは production、release/*、hotfix/* です")
	errGraphifyDetached   = xerrors.New("detached HEAD です")
	errGraphifyPRLookup   = xerrors.New("GitHub のオープン PR を確認できません")
	errGraphifyPRResponse = xerrors.New("GitHub のオープン PR 一覧の形式が不正です")
	errGraphifyPRLimit    = xerrors.New("GitHub のオープン PR が照会上限に達しました")
	errGraphifyMultiplePR = xerrors.New("対象ブランチのオープン PR が複数あります")
	errGraphifyPRCycle    = xerrors.New("オープン PR のベースが循環しています")
)

type graphifyPullRequest struct {
	HeadRefName       string `json:"headRefName"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository *bool  `json:"isCrossRepository"`
}

func resolveSourceBranch(override string, run commandRunner) (string, error) {
	branch, err := graphifySourceBranch(override, run)
	if err != nil && override != "" {
		return "", xerrors.Wrap(err, "GRAPHIFY_BRANCH の値 "+strconv.Quote(override)+" から共有グラフを取得できません")
	}
	if err != nil {
		return "", xerrors.Wrap(err, "共有グラフの取得元を特定できません。GRAPHIFY_BRANCH を指定してください")
	}

	return branch, nil
}

func graphifySourceBranch(override string, run commandRunner) (string, error) {
	if override != "" {
		if err := validateGraphifyBranch(override, run); err != nil {
			return "", err
		}
		if !publishesGraphify(override) {
			return "", errGraphifyOverride
		}

		return override, nil
	}

	out, err := run("git", "branch", "--show-current")
	if err != nil {
		return "", errGraphifyBranchGit
	}

	current := strings.TrimSpace(out)
	if current == "" {
		return "", errGraphifyDetached
	}
	if publishesGraphify(current) {
		return current, nil
	}

	repository, err := originRepository(run)
	if err != nil {
		return "", err
	}

	return graphifyBranchFromPRs(current, repository, run)
}

func validateGraphifyBranch(branch string, run commandRunner) error {
	if branch == "" || branch == "@" || branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") {
		return errGraphifyBranchName
	}
	if _, err := run("git", "check-ref-format", graphifyBranchRefPrefix+branch); err != nil {
		return errGraphifyBranchName
	}

	return nil
}

func publishesGraphify(branch string) bool {
	if branch == "production" {
		return true
	}

	family, line, found := strings.Cut(branch, "/")

	return found && line != "" && (family == "release" || family == "hotfix")
}

func originRepository(run commandRunner) (string, error) {
	out, err := run("git", "remote", "get-url", "origin")
	if err != nil {
		return "", errGraphifyOrigin
	}

	match := graphifyOriginPattern.FindStringSubmatch(strings.TrimSpace(out))
	if match == nil {
		return "", errGraphifyOrigin
	}

	repository := strings.TrimSuffix(match[2], ".git")
	if repository == "" || repository == "." || repository == ".." {
		return "", errGraphifyOrigin
	}

	return match[1] + "/" + repository, nil
}

func graphifyBranchFromPRs(current, repository string, run commandRunner) (string, error) {
	visited := make(map[string]struct{})

	for branch := current; ; {
		if publishesGraphify(branch) {
			return branch, nil
		}
		if _, exists := visited[branch]; exists {
			return "", errGraphifyPRCycle
		}
		visited[branch] = struct{}{}

		base, err := graphifyPRBase(branch, repository, run)
		if err != nil {
			return "", err
		}
		if base == "" {
			if branch == current {
				return graphifyOriginUpstream(current, run)
			}

			return "", errGraphifyBranch
		}

		branch = base
	}
}

func graphifyPRBase(branch, repository string, run commandRunner) (string, error) {
	out, err := run("gh", "pr", "list",
		"--repo", "github.com/"+repository, "--head="+branch, "--state=open",
		"--limit="+strconv.Itoa(graphifyPullRequestLimit), "--json", "headRefName,baseRefName,isCrossRepository",
	)
	if err != nil {
		return "", errGraphifyPRLookup
	}

	var prs []graphifyPullRequest
	if err := json.Unmarshal([]byte(out), &prs); err != nil || prs == nil {
		return "", errGraphifyPRResponse
	}
	if len(prs) >= graphifyPullRequestLimit {
		return "", errGraphifyPRLimit
	}

	var base string
	for _, pr := range prs {
		if pr.HeadRefName == "" || pr.IsCrossRepository == nil {
			return "", errGraphifyPRResponse
		}
		if *pr.IsCrossRepository || pr.HeadRefName != branch {
			continue
		}
		if base != "" {
			return "", errGraphifyMultiplePR
		}
		if err := validateGraphifyBranch(pr.BaseRefName, run); err != nil {
			return "", errGraphifyPRResponse
		}

		base = pr.BaseRefName
	}

	return base, nil
}

func graphifyOriginUpstream(branch string, run commandRunner) (string, error) {
	ref := graphifyBranchRefPrefix + branch
	out, err := run("git", "for-each-ref", "--format=%(refname)%09%(upstream:remotename)%09%(upstream:remoteref)", ref)
	if err != nil {
		return "", errGraphifyBranchGit
	}

	for line := range strings.SplitSeq(out, "\n") {
		upstream, exact := strings.CutPrefix(line, ref+"\torigin\t"+graphifyBranchRefPrefix)
		if !exact || !publishesGraphify(upstream) {
			continue
		}
		if err := validateGraphifyBranch(upstream, run); err != nil {
			return "", err
		}

		return upstream, nil
	}

	return "", errGraphifyBranch
}
