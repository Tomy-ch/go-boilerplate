// Package workflow は、GitHub Actions の workflow と composite action の定義を読み、ジョブ、ステップ、
// 値を元の行番号と一緒に渡す。
package workflow

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// Dir は、リポジトリのルートから見た workflow の置き場。
	Dir = ".github/workflows"
	// CommentAction は、PR コメントを投稿するローカルアクションの `uses:` の値。
	CommentAction = "./.github/actions/upsert-pr-comment"
	// Space は、正規表現の文字クラスの中に書く空白の集合。
	// Go の `\s` は ASCII の空白しか含まないので、全角の空白や NBSP を足している。
	Space = `\s\v\x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`
)

var (
	// ErrNoWorkflows は、検査の対象になる workflow が 1 本も無いことを表す。
	ErrNoWorkflows = xerrors.New(Dir + "/ のワークフローが 0 件です（リポジトリルートで実行してください。" +
		"ワークフローを持たないリポジトリなら、この検査を呼ぶ make のターゲットから外してください）")
	// ErrNoJobs は、workflow の `jobs:` が無いか、空か、マップでないことを表す。
	ErrNoJobs = xerrors.New("jobs: にジョブがありません")
	// ErrShape は、ジョブやステップが、読み取れる形で書かれていないことを表す。
	ErrShape = xerrors.New("定義の形が違います")

	errNoSteps = xerrors.New("runs.steps: にステップがありません")
)

var workflowExts = []string{".yaml", ".yml"}

// File は workflow 定義 1 本。Path はリポジトリのルートからの `/` 区切りの相対パス。
type File struct {
	Path string
	// Lines は元のファイルの全行。
	Lines []string
	// Root は定義の全体。
	Root Node
	Jobs []Job
}

// Job は `jobs:` 直下の 1 ジョブ。Line は見出しの行。
type Job struct {
	Node

	ID    string
	Steps []Step
}

// Step は `steps:` 配下の 1 ステップ。Line はマップが始まる行。
type Step struct {
	Node
}

// Calls は、ステップが action を呼ぶかを返す。末尾の `/` のような、パスの書き方の違いは区別しない。
func (s Step) Calls(action string) bool {
	uses := s.Field("uses").Text()

	return uses != "" && path.Clean(uses) == path.Clean(action)
}

// Load は root 配下の workflow 定義をすべて、名前順に読む。1 本も無ければ ErrNoWorkflows を返す。
func Load(root string) ([]File, error) {
	names, err := listNames(root)
	if err != nil {
		return nil, err
	}

	paths := SelectFiles(names, Dir)
	if len(paths) == 0 {
		return nil, ErrNoWorkflows
	}

	files := make([]File, 0, len(paths))
	for _, rel := range paths {
		body, err := ReadFile(root, rel)
		if err != nil {
			return nil, err
		}
		file, err := Parse(rel, string(body))
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}

	return files, nil
}

// listNames は workflow の置き場にある名前を返す。置き場が無ければ空を返す。
func listNames(root string) ([]string, error) {
	dir, err := os.OpenInRoot(root, filepath.FromSlash(Dir))
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+Dir)
	}
	defer func() { _ = dir.Close() }()

	names, err := dir.Readdirnames(-1)

	return names, xerrors.Wrap(err, "read "+Dir)
}

// ReadFile は root 配下の rel を読む。root の外を指すシンボリックリンクはたどらずに失敗する。
func ReadFile(root, rel string) ([]byte, error) {
	file, err := os.OpenInRoot(root, filepath.FromSlash(rel))
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+rel)
	}
	defer func() { _ = file.Close() }()

	body, err := io.ReadAll(file)

	return body, xerrors.Wrap(err, "read "+rel)
}

// SelectFiles は、names のうち workflow 定義のものを名前順に並べ、dir を前に付けて返す。
func SelectFiles(names []string, dir string) []string {
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if slices.ContainsFunc(workflowExts, func(ext string) bool { return strings.HasSuffix(name, ext) }) {
			selected = append(selected, path.Join(dir, name))
		}
	}
	slices.Sort(selected)

	return selected
}

// Parse は workflow の本文 source を読む。`jobs:` が無いか、空か、マップでなければ ErrNoJobs を返し、
// 形の違うジョブやステップがあれば、読み飛ばさず ErrShape を返す。rel はエラーと File に載せるパス。
func Parse(rel, source string) (File, error) {
	root, err := parseDocument(source)
	if err != nil {
		return File{}, xerrors.Wrap(err, rel)
	}

	jobs, err := readJobs(root)
	if err != nil {
		return File{}, xerrors.Wrap(err, rel)
	}

	return File{Path: rel, Lines: strings.Split(source, "\n"), Root: root, Jobs: jobs}, nil
}

// ParseAction は composite action の本文 source を読み、`runs.steps` のステップを返す。1 つも無ければ errNoSteps を返す。
func ParseAction(rel, source string) ([]Step, error) {
	root, err := parseDocument(source)
	if err != nil {
		return nil, xerrors.Wrap(err, rel)
	}

	steps, err := readSteps(root.Field("runs"))
	if err != nil {
		return nil, xerrors.Wrap(err, rel)
	}
	if len(steps) == 0 {
		return nil, xerrors.Wrap(errNoSteps, rel)
	}

	return steps, nil
}

func readJobs(root Node) ([]Job, error) {
	entries := root.Field("jobs").entries()
	if len(entries) == 0 {
		return nil, ErrNoJobs
	}

	jobs := make([]Job, 0, len(entries))
	for _, e := range entries {
		if e.value.entries() == nil {
			return nil, shapeError(e.key.Line, "ジョブがマップではありません")
		}
		steps, err := readSteps(e.value)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, Job{Node: Node{Line: e.key.Line, yaml: e.value.yaml}, ID: e.key.Text(), Steps: steps})
	}

	return jobs, nil
}

// readSteps は owner の `steps:` を読む。`steps:` が無ければ空を返す。
func readSteps(owner Node) ([]Step, error) {
	list := owner.Field("steps")
	if list.yaml == nil {
		return nil, nil
	}
	items := list.items()
	if items == nil {
		return nil, shapeError(list.Line, "steps: が列ではありません")
	}

	steps := make([]Step, 0, len(items))
	for _, item := range items {
		if item.entries() == nil {
			return nil, shapeError(item.Line, "ステップがマップではありません")
		}
		steps = append(steps, Step{Node: item})
	}

	return steps, nil
}

func shapeError(line int, problem string) error {
	return xerrors.Wrap(ErrShape, fmt.Sprintf("%d 行目: %s", line, problem))
}
