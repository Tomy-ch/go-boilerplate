package dbslot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// GitUnavailable は、git 実行ファイルも .git も無い状態です。
	GitUnavailable GitContext = iota
	// GitNoRepository は、git はあるが作業ディレクトリが git リポジトリでない状態です。
	GitNoRepository
	// GitMainCheckout は、主 checkout です（git-dir と git-common-dir が一致する）。
	GitMainCheckout
	// GitLinkedWorktree は、git worktree add で作ったリンク worktree です（両者が食い違う）。
	GitLinkedWorktree
)

const (
	// gitDirsFields は `git rev-parse --git-dir --git-common-dir` が返す行数です。
	gitDirsFields = 2
)

var (
	// errGitMissing は、git リポジトリなのに git 実行ファイルが無いことを表します。
	errGitMissing = xerrors.New(
		"this is a git repository but git was not found, so its databases and containers cannot be told apart; put git on PATH",
	)

	// errGitLayoutUnreadable は、git リポジトリではあるのにその構成を読み取れなかったことを表します。
	errGitLayoutUnreadable = xerrors.New("git repository exists but its layout could not be read")

	// gitRedirects は、呼び出し元の環境にあると、root ではない別のリポジトリを git に見せる変数です。
	gitRedirects = []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_PREFIX",
	}
)

// GitContext は、この checkout がどの git 文脈にあるかを表します。
// 文脈ごとの扱いは RequireOwner を参照。
type GitContext int

// GitProbe は、git 文脈の判定に使う外部依存の注入点です（テストで差し替えます）。
type GitProbe struct {
	// LookGit は、git 実行ファイルが使えるかを返します。
	LookGit func() error
	// GitDirs は、root で `git rev-parse --git-dir --git-common-dir` を実行した標準出力を返します。
	GitDirs func(ctx context.Context, root string) (string, error)
	// HasGitEntry は、root か その祖先に .git が存在するかを返します。
	HasGitEntry func(root string) bool
}

// String は、GitContext の表示名を返します。
func (c GitContext) String() string {
	switch c {
	case GitUnavailable:
		return "git-unavailable"
	case GitNoRepository:
		return "no-repository"
	case GitMainCheckout:
		return "main-checkout"
	case GitLinkedWorktree:
		return "linked-worktree"
	default:
		return "unknown"
	}
}

// inspectGit は、git 文脈を判定します。
// git を引けなかったときは、.git の有無で「リポジトリでない」と「リポジトリなのに読めない」を
// 分けます。git のエラーメッセージはロケールで変わるため、メッセージは判定材料にしません。
func (r *Resolver) inspectGit(ctx context.Context) (GitContext, error) {
	if err := r.probe.LookGit(); err != nil {
		if r.probe.HasGitEntry(r.cfg.Root) {
			return 0, xerrors.Wrap(errGitMissing, err.Error())
		}

		return GitUnavailable, nil
	}

	out, err := r.probe.GitDirs(ctx, r.cfg.Root)
	if err != nil {
		if r.probe.HasGitEntry(r.cfg.Root) {
			return 0, xerrors.Wrap(errGitLayoutUnreadable, err.Error())
		}

		return GitNoRepository, nil
	}

	fields := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(fields) != gitDirsFields {
		return 0, xerrors.Wrap(errGitLayoutUnreadable, "unexpected `git rev-parse` output: "+strconv.Quote(out))
	}

	if r.absDir(fields[0]) == r.absDir(fields[1]) {
		return GitMainCheckout, nil
	}

	return GitLinkedWorktree, nil
}

// absDir は、git が返したパス（cwd 相対のことがある）を比較できる形へ揃えます。
func (r *Resolver) absDir(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.cfg.Root, path)
	}

	return filepath.Clean(path)
}

// GitBranch は、root で checkout 中のブランチ名を返します。読み取れなければ "-" を返します。
func GitBranch(ctx context.Context, root string) string {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = root
	cmd.Env = withoutGitRedirects(os.Environ())

	out, err := cmd.Output()
	if err != nil {
		return "-"
	}

	return strings.TrimSpace(string(out))
}

// realGitProbe は、ホストの git を使う GitProbe を返します。
func realGitProbe() GitProbe {
	return GitProbe{
		LookGit: func() error {
			_, err := exec.LookPath("git")

			return err
		},
		GitDirs: func(ctx context.Context, root string) (string, error) {
			cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-dir", "--git-common-dir")
			cmd.Dir = root
			cmd.Env = withoutGitRedirects(os.Environ())
			out, err := cmd.Output()

			return string(out), err
		},
		HasGitEntry: hasGitEntry,
	}
}

func withoutGitRedirects(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")

		return slices.Contains(gitRedirects, name)
	})
}

// hasGitEntry は、dir か その祖先に .git（ディレクトリ、またはリンク worktree の .git ファイル）が
// あるかを返します。
func hasGitEntry(dir string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}

		dir = parent
	}
}
