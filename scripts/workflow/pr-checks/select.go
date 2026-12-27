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

// revisions は、検査を選ぶために読む git のコミットか木です。
type revisions struct {
	base   string
	head   string
	merged string
}

// destination は、pull request の宛先と、それが環境ブランチへの昇格かどうかを表します。
type destination struct {
	branch    string
	promotion bool
}

// selection は、gate が待つ検査と、workflow が消えていて待たない検査を表します。
// released は base の印による検査、promoted は印が無く昇格のために待たない検査です。
// names は、workflow のファイル名から宣言の name を引きます。
type selection struct {
	required     []string
	released     []string
	promoted     []string
	names        map[string]string
	changedFiles int
}

func runGit(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output() //nolint:gosec // シェルを通さず、GitHub の値は SHA と refs/heads/ 付きの名前だけを渡す
	if err != nil {
		return "", &detailError{errGit, "git " + strings.Join(args, " ") + ": " + err.Error()}
	}
	return string(out), nil
}

func selectChecks(ctx context.Context, git gitRunner, headSHA string, to destination) (selection, error) {
	merge := revisions{base: "HEAD^1", head: "HEAD^2", merged: "HEAD"}
	head, err := git(ctx, "rev-parse", "--verify", merge.head)
	if err != nil {
		return selection{}, err
	}
	if strings.TrimSpace(head) != headSHA {
		return selection{}, &detailError{errMergeCommit, strings.TrimSpace(head) + " != " + headSHA}
	}
	return selectFrom(ctx, git, merge, to)
}

func selectFrom(ctx context.Context, git gitRunner, revs revisions, to destination) (selection, error) {
	files, changed, err := changedFiles(ctx, git, revs)
	if err != nil {
		return selection{}, err
	}

	base, err := declarationsAt(ctx, git, revs.base)
	if err != nil {
		return selection{}, err
	}
	proposed, err := declarationsAt(ctx, git, revs.merged)
	if err != nil {
		return selection{}, err
	}
	if base == nil && proposed == nil {
		return selection{}, &detailError{errNoDeclaration, declarationFile}
	}

	workflows, err := workflowsAt(ctx, git, revs.merged)
	if err != nil {
		return selection{}, err
	}
	selected, err := resolveChecks(base, proposed, workflows, to, files)
	selected.changedFiles = changed
	selected.names = checkNames(proposed, base)
	return selected, err
}

// changedFiles は、paths に当てるパスと、変更したファイルの数を返します。
// GitHub は名前を変えたファイルを移動元と移動先の両方で paths に当てるため、パスは 1 件につき 2 つになります。
func changedFiles(ctx context.Context, git gitRunner, revs revisions) ([]string, int, error) {
	diff, err := git(ctx, "diff", "--name-status", "-z", "-M", "-l0", revs.base+"..."+revs.head)
	if err != nil {
		return nil, 0, err
	}
	if diff == "" {
		return nil, 0, nil
	}
	var paths []string
	changed := 0
	for fields := strings.Split(strings.TrimSuffix(diff, "\x00"), "\x00"); len(fields) > 0; changed++ {
		width := 1
		if strings.HasPrefix(fields[0], "R") {
			width = 2
		}
		if len(fields) <= width {
			return nil, 0, &detailError{errGit, "git diff --name-status: " + fields[0] + " に続くパスがありません"}
		}
		paths = append(paths, fields[1:1+width]...)
		fields = fields[1+width:]
	}
	return paths, changed, nil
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
		selected, problems = base.resolve(workflows, to, files)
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

func checkNames(sources ...*declarations) map[string]string {
	names := map[string]string{}
	for _, source := range sources {
		if source == nil {
			continue
		}
		for workflow, check := range source.checks {
			names[workflow] = check.name
		}
	}
	return names
}

func (d *declarations) resolve(
	workflows map[string]bool, to destination, files []string,
) (selection, problemsError) {
	var selected selection
	var problems problemsError
	for _, name := range d.names {
		check := d.checks[name]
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
	return selected, problems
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
