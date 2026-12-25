package main

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

const nameOnly = "--name-only"

type gitRunner func(ctx context.Context, args ...string) (string, error)

// destination は、pull request の宛先と、それが環境ブランチへの昇格かどうかを表します。
type destination struct {
	branch    string
	promotion bool
}

// selection は、gate が待つ検査と、workflow が消えていて待たない検査を表します。
// released は base の印による検査、promoted は印が無く昇格のために待たない検査です。
type selection struct {
	required     []string
	released     []string
	promoted     []string
	changedFiles int
}

func runGit(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output() //nolint:gosec // 引数はこのファイルの定数だけ
	if err != nil {
		return "", &detailError{errGit, "git " + strings.Join(args, " ") + ": " + err.Error()}
	}
	return string(out), nil
}

func selectChecks(ctx context.Context, git gitRunner, headSHA string, to destination) (selection, error) {
	head, err := git(ctx, "rev-parse", "--verify", "HEAD^2")
	if err != nil {
		return selection{}, err
	}
	if strings.TrimSpace(head) != headSHA {
		return selection{}, &detailError{errMergeCommit, strings.TrimSpace(head) + " != " + headSHA}
	}
	diff, err := git(ctx, "diff", nameOnly, "-z", "-M", "-l0", "HEAD^1...HEAD^2")
	if err != nil {
		return selection{}, err
	}
	files := strings.FieldsFunc(diff, func(r rune) bool { return r == 0 })

	base, err := declarationsAt(ctx, git, "HEAD^1")
	if err != nil {
		return selection{}, err
	}
	proposed, err := declarationsAt(ctx, git, "HEAD")
	if err != nil {
		return selection{}, err
	}
	if base == nil && proposed == nil {
		return selection{}, &detailError{errNoDeclaration, declarationFile}
	}

	workflows, err := workflowsAt(ctx, git, "HEAD")
	if err != nil {
		return selection{}, err
	}
	selected, err := resolveChecks(base, proposed, workflows, to, files)
	selected.changedFiles = len(files)
	return selected, err
}

func declarationsAt(ctx context.Context, git gitRunner, rev string) (*declarations, error) {
	listed, err := git(ctx, "ls-tree", nameOnly, rev, "--", declarationFile)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(listed) == "" {
		return nil, nil //nolint:nilnil // 宣言の無い base は異常ではなく、呼び出し元が PR の側の宣言へ切り替える
	}
	raw, err := git(ctx, "show", rev+":"+declarationFile)
	if err != nil {
		return nil, err
	}
	decls, err := parseDeclarations(raw)
	if err != nil {
		return nil, &detailError{err, rev}
	}
	return decls, nil
}

func workflowsAt(ctx context.Context, git gitRunner, rev string) (map[string]bool, error) {
	listed, err := git(ctx, "ls-tree", nameOnly, "-z", rev, "--", workflowDir+"/")
	if err != nil {
		return nil, err
	}
	workflows := map[string]bool{}
	for path := range strings.SplitSeq(listed, "\x00") {
		workflows[strings.TrimPrefix(path, workflowDir+"/")] = true
	}
	return workflows, nil
}

func resolveChecks(
	base, proposed *declarations, workflows map[string]bool, to destination, files []string,
) (selection, error) {
	var selected selection
	var problems problemsError
	if base != nil {
		for _, name := range base.names {
			check := base.checks[name]
			switch {
			case workflows[name]:
				if check.applies(to.branch, files) {
					selected.required = append(selected.required, name)
				}
			case check.removable != "":
				selected.released = append(selected.released, name)
			case to.promotion:
				selected.promoted = append(selected.promoted, name)
			default:
				problems = append(problems, &detailError{errNotRemovable, name})
			}
		}
	}
	if proposed != nil {
		decided := slices.Concat(selected.required, selected.released, selected.promoted)
		for _, name := range proposed.names {
			if proposed.checks[name].applies(to.branch, files) && !slices.Contains(decided, name) {
				selected.required = append(selected.required, name)
			}
		}
	}
	if len(problems) > 0 {
		return selected, problems
	}
	return selected, nil
}

func (c *prCheck) applies(baseBranch string, files []string) bool {
	if c.targets != nil && !c.targets.matches(baseBranch) {
		return false
	}
	return c.watched == nil || slices.ContainsFunc(files, c.watched.matches)
}

func (s selection) note() string {
	if s.changedFiles <= maxFilteredFiles {
		return ""
	}
	return "変更が " + strconv.Itoa(s.changedFiles) + " ファイルあり、GitHub が paths を判定する上限の " +
		strconv.Itoa(maxFilteredFiles) + " を超えています。検査が起動しなかったときの手順は " + setupGuide + " にあります"
}
