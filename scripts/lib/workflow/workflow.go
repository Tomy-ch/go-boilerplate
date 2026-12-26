// Package workflow は、GitHub Actions の workflow 定義を行と桁で読むための切り出しを 1 箇所へ集める。
//
// YAML として解釈しないのは、報告に元の行番号が要り、コメントを含む元の書き方も見る検査があるため。
package workflow

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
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

// trailing は、キーや値の後ろに許す空白と行末コメント。
const trailing = `[ \t]*(?:#[^\r]*)?$`

var (
	// ErrNoWorkflows は、検査の対象になる workflow が 1 本も無いことを表す。
	ErrNoWorkflows = xerrors.New(Dir + "/ にワークフローが見つかりません（リポジトリルートで実行してください）")
	// ErrNoJobs は、workflow から `jobs:` を読み取れないことを表す。
	ErrNoJobs = xerrors.New("jobs: が見つかりません")
)

var (
	jobsKeyRe = regexp.MustCompile(`^jobs:` + trailing)
	// 引用符や行末コメントといった書き方の差で外れると、検査がそのジョブを黙って見なくなる。
	jobHeaderRe  = regexp.MustCompile(`^ {2}(?:"([A-Za-z0-9_-]+)"|'([A-Za-z0-9_-]+)'|([A-Za-z0-9_-]+)):` + trailing)
	stepsKeyRe   = regexp.MustCompile(`^ {4}steps:` + trailing)
	stepItemRe   = regexp.MustCompile(`^ {6}- `)
	topLevelRe   = regexp.MustCompile(`^[^#` + Space + `]`)
	stepsEndRe   = regexp.MustCompile(`^ {0,4}[^#` + Space + `]`)
	workflowExts = []string{".yaml", ".yml"}
)

// File は workflow 定義 1 本。Path はリポジトリのルートからの `/` 区切りの相対パス。
type File struct {
	Path   string
	Source string
}

// Line は 1 行とその行番号（1 始まり）。
type Line struct {
	Number int
	Text   string
}

// Job は `jobs:` 直下の 1 ジョブ。Number は見出し行の行番号で、Lines は見出し行を含まない。
type Job struct {
	ID     string
	Number int
	Lines  []Line
}

// Step は `steps:` 配下の 1 ステップ。Number は `- ` で始まる先頭行の行番号。
type Step struct {
	Number int
	Lines  []Line
}

// Split は workflow をジョブに切り出した結果。
type Split struct {
	Jobs []Job
	// Preamble は `jobs:` の外側の行。トップレベルの `env:` のように、どのジョブにも届くものを含む。
	Preamble []Line
}

// Load は root 配下の workflow 定義をすべて読む。1 本も無ければ ErrNoWorkflows を返す。
func Load(root string) ([]File, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(Dir)))
	if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return nil, xerrors.Wrap(err, "read "+Dir)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	paths := SelectFiles(names, Dir)
	if len(paths) == 0 {
		return nil, ErrNoWorkflows
	}

	files := make([]File, 0, len(paths))
	for _, rel := range paths {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // G304: 走査結果のみ
		if err != nil {
			return nil, xerrors.Wrap(err, "read "+rel)
		}
		files = append(files, File{Path: rel, Source: string(body)})
	}

	return files, nil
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

// UsesPattern は、`uses:` に action を指定した行へ当たる正規表現を返す。
func UsesPattern(action string) *regexp.Regexp {
	return regexp.MustCompile(`uses:[ \t]*["']?` + regexp.QuoteMeta(action) + `["']?` + trailing)
}

// StepUsesPattern は UsesPattern のうち、ステップのキーの桁に書かれた行だけに当たる正規表現を返す。
func StepUsesPattern(action string) *regexp.Regexp {
	return regexp.MustCompile(`^(?: {6}- | {8})` + UsesPattern(action).String())
}

// SplitJobs は、workflow の本文をジョブに切り出す。`jobs:` が無ければ ErrNoJobs を返す。
func SplitJobs(source string) (Split, error) {
	texts := strings.Split(source, "\n")
	lines := make([]Line, 0, len(texts))
	for i, text := range texts {
		lines = append(lines, Line{Number: i + 1, Text: text})
	}

	start := slices.IndexFunc(lines, func(line Line) bool { return jobsKeyRe.MatchString(line.Text) })
	if start == -1 {
		return Split{}, ErrNoJobs
	}

	body := lines[start+1:]
	// 桁 0 のコメントはトップレベルのキーではない。ここで打ち切ると、以降のジョブが検査から外れる。
	end := slices.IndexFunc(body, func(line Line) bool { return topLevelRe.MatchString(line.Text) })
	if end == -1 {
		end = len(body)
	}

	var jobs []Job
	for _, line := range body[:end] {
		if m := jobHeaderRe.FindStringSubmatch(line.Text); m != nil {
			jobs = append(jobs, Job{ID: m[1] + m[2] + m[3], Number: line.Number})
			continue
		}
		if len(jobs) > 0 {
			current := &jobs[len(jobs)-1]
			current.Lines = append(current.Lines, line)
		}
	}

	return Split{Jobs: jobs, Preamble: slices.Concat(lines[:start], body[end:])}, nil
}

// SplitSteps は、ジョブの本文をステップに切り出す。`steps:` が無ければ空を返す。
func SplitSteps(job Job) []Step {
	start := slices.IndexFunc(job.Lines, func(line Line) bool { return stepsKeyRe.MatchString(line.Text) })
	if start == -1 {
		return nil
	}

	var steps []Step
	for _, line := range job.Lines[start+1:] {
		if stepsEndRe.MatchString(line.Text) {
			break
		}
		if stepItemRe.MatchString(line.Text) {
			steps = append(steps, Step{Number: line.Number})
		}
		if len(steps) > 0 {
			current := &steps[len(steps)-1]
			current.Lines = append(current.Lines, line)
		}
	}

	return steps
}
