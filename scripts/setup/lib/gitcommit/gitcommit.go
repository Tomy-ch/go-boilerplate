// Package gitcommit は、撤去の道具が、撤去の単位ごとにコミットを積む処理を持つ。
package gitcommit

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// 呼び出し元の環境にあると、dir ではない別のリポジトリや index を操作させる変数。
var redirects = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_PREFIX",
}

// DirtyError は、作業ツリーに未コミットの変更があることを表す。
type DirtyError struct {
	Status string
}

// State は、ある時点の HEAD と、作業ツリーがその commit と違うところ。
type State struct {
	Commit  string
	Missing []string // commit に在って、作業ツリーに無いパス
	Added   []string // commit に無く、ステージ済みで、作業ツリーに在るパス
}

// Error は、理由と、変更のあるファイルを返す。
func (e *DirtyError) Error() string {
	return "作業ツリーに未コミットの変更があります。撤去は単位ごとにコミットを積むため、\n" +
		"未コミットの変更があると撤去のコミットに混ざり、`git revert` で撤去だけを戻せなくなります。\n" +
		"コミットするか退避してから再実行してください。\n\n" + e.Status
}

// ReadState は、dir のリポジトリの、いまの State を返す。commit が 1 つも無ければ失敗する。
func ReadState(ctx context.Context, dir string) (State, error) {
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return State{}, err
	}

	deleted, err := changedPaths(ctx, dir, "--diff-filter=D")
	if err != nil {
		return State{}, err
	}

	added, err := changedPaths(ctx, dir, "--cached", "--diff-filter=A")
	if err != nil {
		return State{}, err
	}

	present := func(rel string) bool {
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))

		return err == nil && !info.IsDir()
	}

	return State{
		Commit: strings.TrimSpace(head),
		// index から外しただけで、作業ツリーに在るファイルも出る。
		Missing: slices.DeleteFunc(deleted, present),
		Added:   slices.DeleteFunc(added, func(rel string) bool { return !present(rel) }),
	}, nil
}

// TrackedFiles は、dir のリポジトリで git が追跡しているファイルを相対パスで返す。
func TrackedFiles(ctx context.Context, dir string) ([]string, error) {
	output, err := git(ctx, dir, "ls-files", "-z")
	if err != nil {
		return nil, err
	}

	return slices.Collect(strings.FieldsFuncSeq(output, func(r rune) bool { return r == 0 })), nil
}

// EnsureClean は、未コミットの変更（追跡外のファイルを含む）があれば DirtyError を返す。
func EnsureClean(ctx context.Context, dir string) error {
	status, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}

	if status != "" {
		return &DirtyError{Status: strings.TrimRight(status, "\n")}
	}

	return nil
}

// Commit は、paths の変更だけをコミットし、ほかにステージ済みの変更があっても含めない。コミットを積んだかを返す。差分が無ければ積まない。
func Commit(ctx context.Context, dir string, paths []string, subject string) (bool, error) {
	if len(paths) == 0 {
		return false, nil
	}

	if _, err := git(ctx, dir, append([]string{"add", "-A", "--"}, paths...)...); err != nil {
		return false, err
	}

	staged, err := git(ctx, dir, append([]string{"diff", "--cached", "--name-only", "--"}, paths...)...)
	if err != nil {
		return false, err
	}

	if staged == "" {
		return false, nil
	}

	// commit-msg フックはコンテナで動く。Docker の無いホストでも撤去が途中で止まらないように飛ばす。
	if _, err := git(ctx, dir, append([]string{"commit", "--no-verify", "-m", subject, "--"}, paths...)...); err != nil {
		return false, err
	}

	return true, nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...) //nolint:gosec // シェルを通さず、引数は道具の宣言から組み立てる
	cmd.Dir = dir
	cmd.Env = withoutRedirects(os.Environ())
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", xerrors.Wrap(err, "git "+args[0]+" に失敗しました: "+strings.TrimSpace(stderr.String()))
	}

	return stdout.String(), nil
}

// changedPaths は、HEAD と違うパスのうち、options で絞ったものを返す。
func changedPaths(ctx context.Context, dir string, options ...string) ([]string, error) {
	args := slices.Concat([]string{"diff", "--name-only", "-z", "--no-renames"}, options, []string{"HEAD", "--"})

	output, err := git(ctx, dir, args...)
	if err != nil {
		return nil, err
	}

	return strings.FieldsFunc(output, func(r rune) bool { return r == 0 }), nil
}

func withoutRedirects(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")

		return slices.Contains(redirects, name)
	})
}
