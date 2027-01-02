package transcript

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// revParseLines は、joinedAt が rev-parse に問い合わせる項目の数です。
const revParseLines = 3

var errOutside = xerrors.New("この clone の作業場所ではありません")

// Git は、git に引数を渡して実行し、標準出力を返します。引数の -C と --git-dir より優先される GIT_ で始まる環境変数は、
// 渡さずに実行します。
type Git func(args ...string) (string, error)

// membership は、作業場所がこの clone のものかを、場所ごとに 1 度だけ確かめます。
type membership struct {
	git       Git
	commonDir string
	worktrees []string
	joined    map[string]*time.Time
}

func newMembership(git Git, commonDir string) *membership {
	return &membership{git: git, commonDir: commonDir, joined: map[string]*time.Time{}}
}

// contains は、at に cwd でした作業が、この clone の中の作業かどうかを返します。確かめられなければ偽です。
func (m *membership) contains(cwd string, at time.Time) bool {
	since, known := m.joined[cwd]
	if !known {
		if joined, err := m.joinedAt(cwd); err == nil {
			since = &joined
		}

		m.joined[cwd] = since
	}

	return since != nil && !at.Before(*since)
}

// joinedAt は、cwd の worktree が作られた時刻です。同じパスに前にあった別の作業場所の分を含めないために使います。
// 主の checkout はゼロ値です。
func (m *membership) joinedAt(cwd string) (time.Time, error) {
	if !filepath.IsAbs(cwd) {
		return time.Time{}, errOutside
	}

	out, err := m.git("-C", cwd, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return time.Time{}, err
	}

	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != revParseLines {
		return time.Time{}, errOutside
	}

	top, admin, own := lines[0], lines[1], lines[2]

	// 別の場所の .git ファイルもこの clone を指せる。
	if registered, err := m.registered(top); err != nil || !registered {
		return time.Time{}, xerrors.Join(errOutside, err)
	}

	if same, err := samePath(own, m.commonDir); err != nil || !same {
		return time.Time{}, xerrors.Join(errOutside, err)
	}

	if admin == own {
		return time.Time{}, nil
	}

	// commondir は、worktree の作成時にだけ書かれる。
	info, err := os.Stat(filepath.Join(admin, "commondir"))
	if err != nil {
		return time.Time{}, err
	}

	return info.ModTime(), nil
}

// registered は、top がこの clone に登録された worktree かどうかを返します。
func (m *membership) registered(top string) (bool, error) {
	if m.worktrees == nil {
		out, err := m.git("--git-dir", m.commonDir, "worktree", "list", "--porcelain")
		if err != nil {
			return false, err
		}

		for line := range strings.Lines(out) {
			if name, found := strings.CutPrefix(strings.TrimRight(line, "\n"), "worktree "); found {
				m.worktrees = append(m.worktrees, name)
			}
		}
	}

	return slices.Contains(m.worktrees, top), nil
}

func samePath(a, b string) (bool, error) {
	realA, errA := filepath.EvalSymlinks(a)
	realB, errB := filepath.EvalSymlinks(b)

	return realA == realB, xerrors.Join(errA, errB)
}
