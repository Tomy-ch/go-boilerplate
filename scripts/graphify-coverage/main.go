// Package main は、意味論抽出の対象文書が最後の行まで読まれたかを、実行の記録と照らすツール。
//
//	-trace:   claude-code-action が書く実行の記録（execution_file）
//	-targets: 対象文書の一覧（-root からの相対パスを 1 行に 1 つ）
//	-root:    対象文書の起点（既定はカレントディレクトリ）
//	-exclude: 文書として数えないファイルかディレクトリ（-root からの相対パスをカンマで区切る）
//
// 抽出を行うサブエージェントは、読んだ範囲を自分で申告する。途中までしか読んでいなくても全行を
// 読んだと申告できるので、申告ではなく Read の結果を根拠にする。
//
// 出力はパス・行番号・件数・費用だけに限る。公開リポジトリのログは誰でも読めるため、記録に
// 含まれる本文やモデルの発話は出さない。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// readTool は、文書の行を番号付きで返すツールの名前。
	readTool = "Read"
	// summaryFileMode は job summary へ追記するときのパーミッション。
	summaryFileMode = 0o600
)

// numberedLine は Read の結果の 1 行。行番号と本文はタブで区切られる。
var numberedLine = regexp.MustCompile(`^\s*(\d+)\t(.*)$`)

var (
	errTraceUnreadable = xerrors.New("cannot read the execution trace")
	errUnread          = xerrors.New("documents were not read to the end")
	errEmptyTargets    = xerrors.New("documents were read although the target list is empty")
)

// event は実行の記録の 1 件のうち、この用途で読む面だけ。
type event struct {
	Type    string   `json:"type"`
	Parent  string   `json:"parent_tool_use_id"` //nolint:tagliatelle // 外部スキーマ
	CostUSD *float64 `json:"total_cost_usd"`     //nolint:tagliatelle // 外部スキーマ
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// block はメッセージの本文を構成する 1 要素。ツールの呼び出しと結果の両方を受ける。
type block struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input struct {
		FilePath string `json:"file_path"` //nolint:tagliatelle // 外部スキーマ
	} `json:"input"`
	ToolUseID string          `json:"tool_use_id"` //nolint:tagliatelle // 外部スキーマ
	IsError   bool            `json:"is_error"`    //nolint:tagliatelle // 外部スキーマ
	Content   json.RawMessage `json:"content"`
}

// reading は、1 つのサブエージェントが 1 つのファイルから受け取った行。
type reading map[int]string

// trace は実行の記録から取り出した、判定に要る事実。
type trace struct {
	// readings はファイルの実体のパスごとに、サブエージェント別の読み取りを持つ。
	readings map[string]map[string]reading
	// costUSD は記録に費用が無いとき nil になる。
	costUSD *float64
}

// gap は最後まで読まれたことを確認できない文書と、確認できない行の範囲。
type gap struct {
	path  string
	lines string
}

// main は 1:1 テスト規約の対象外で分岐を検査できないため、判断は run に置きます。
func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], os.Getenv("GITHUB_STEP_SUMMARY")); err != nil {
		log.Fatalf("%v", err)
	}
}

// run は、対象文書のうち最後まで読まれたことを確認できないものがあればエラーを返します。
// 費用と該当文書は、成否にかかわらず summary が指すファイルへ追記します。
func run(args []string, summary string) error {
	fs := flag.NewFlagSet("graphify-coverage", flag.ContinueOnError)
	tracePath := fs.String("trace", "", "実行の記録")
	targetsPath := fs.String("targets", "", "対象文書の一覧")
	root := fs.String("root", ".", "対象文書の起点")
	exclude := fs.String("exclude", "", "文書として数えないファイルかディレクトリ")

	if err := fs.Parse(args); err != nil {
		if xerrors.Is(err, flag.ErrHelp) {
			return nil
		}

		return xerrors.Wrap(err, "failed to parse flags")
	}

	recorded, err := loadTrace(*tracePath, *root)
	if err != nil {
		return xerrors.Join(err, publish(summary, "実行の記録を読めないため、費用と読み取りの範囲を確認できません。\n"))
	}

	targets, err := loadTargets(*targetsPath)
	if err != nil {
		return xerrors.Join(err, publish(summary,
			renderCost(recorded.costUSD)+"\n対象文書の一覧を読めないため、読み取りの範囲を確認できません。\n"))
	}

	gaps := findGaps(*root, targets, recorded.readings)
	if err := publish(summary, render(len(targets), gaps, recorded.costUSD)); err != nil {
		return err
	}
	if len(gaps) > 0 {
		return xerrors.Wrap(errUnread, fmt.Sprintf("%d of %d", len(gaps), len(targets)))
	}
	if read := countRead(*root, recorded.readings, strings.Split(*exclude, ",")); len(targets) == 0 && read > 0 {
		return xerrors.Wrap(errEmptyTargets, strconv.Itoa(read))
	}

	return nil
}

func loadTargets(name string) ([]string, error) {
	body, err := os.ReadFile(name) //nolint:gosec // 呼び出し元の workflow が渡す固定のパス
	if err != nil {
		return nil, xerrors.Wrap(err, "対象文書の一覧を読めません")
	}

	var targets []string
	for line := range strings.SplitSeq(string(body), "\n") {
		if line != "" {
			targets = append(targets, line)
		}
	}

	return targets, nil
}

// loadTrace は、サブエージェントが成功させた Read だけを集めます。呼び出し元のエージェントが
// 読んだ文書は、抽出の入力になっていないので数えません。
func loadTrace(name, root string) (trace, error) {
	body, err := os.ReadFile(name) //nolint:gosec // 呼び出し元の workflow が渡す固定のパス
	if err != nil {
		return trace{}, xerrors.Wrap(errTraceUnreadable, err.Error())
	}

	var events []event
	if err := json.Unmarshal(body, &events); err != nil {
		// json のエラー文は記録の中身の一部を含むので、公開ログへ渡さない。
		return trace{}, xerrors.Wrap(errTraceUnreadable, "invalid JSON")
	}
	if len(events) == 0 {
		return trace{}, xerrors.Wrap(errTraceUnreadable, "no events")
	}

	type call struct{ agent, file string }
	calls := map[string]call{}
	recorded := trace{readings: map[string]map[string]reading{}}

	for _, e := range events {
		if e.CostUSD != nil {
			recorded.costUSD = e.CostUSD
		}

		for _, b := range blocks(e.Message.Content) {
			switch {
			case b.Type == "tool_use" && b.Name == readTool && e.Parent != "":
				calls[b.ID] = call{agent: e.Parent, file: resolve(root, b.Input.FilePath)}
			case b.Type == "tool_result" && !b.IsError:
				if c, ok := calls[b.ToolUseID]; ok {
					recorded.add(c.file, c.agent, text(b.Content))
				}
			}
		}
	}

	return recorded, nil
}

func (t trace) add(file, agent, result string) {
	if t.readings[file] == nil {
		t.readings[file] = map[string]reading{}
	}
	if t.readings[file][agent] == nil {
		t.readings[file][agent] = reading{}
	}

	for line := range strings.SplitSeq(result, "\n") {
		m := numberedLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if number, err := strconv.Atoi(m[1]); err == nil {
			t.readings[file][agent][number] = m[2]
		}
	}
}

// blocks は、メッセージの本文が文字列だけのときは空を返します。
func blocks(content json.RawMessage) []block {
	var parsed []block
	if err := json.Unmarshal(content, &parsed); err != nil {
		return nil
	}

	return parsed
}

// text は、文字列と要素の並びのどちらで書かれた結果からも本文を取り出します。
func text(content json.RawMessage) string {
	var plain string
	if err := json.Unmarshal(content, &plain); err == nil {
		return plain
	}

	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &parts); err != nil {
		return ""
	}

	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Text)
	}

	return strings.Join(texts, "\n")
}

// resolve は、相対パスとシンボリックリンクの違いを吸収した実体のパスを返します。
func resolve(root, name string) string {
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	if absolute, err := filepath.Abs(name); err == nil {
		name = absolute
	}
	if actual, err := filepath.EvalSymlinks(name); err == nil {
		return actual
	}

	return filepath.Clean(name)
}

// findGaps は、1 つのサブエージェントが全行を受け取った文書だけを読了とみなします。
// 複数のサブエージェントの断片を足し合わせても、文書全体を見て抽出したことにはなりません。
// 実物を読めない文書は照合できないので、欠けとして扱います。
func findGaps(root string, targets []string, readings map[string]map[string]reading) []gap {
	var gaps []gap

	for _, target := range targets {
		file := resolve(root, target)
		body, err := os.ReadFile(file) //nolint:gosec // graphify が列挙したリポジトリ内の文書
		if err != nil {
			gaps = append(gaps, gap{path: target, lines: "照合できません"})

			continue
		}

		lines := splitLines(string(body))
		missing := missingLines(lines, nil)
		for _, r := range readings[file] {
			if candidate := missingLines(lines, r); len(candidate) < len(missing) {
				missing = candidate
			}
		}
		if len(missing) > 0 {
			gaps = append(gaps, gap{path: target, lines: ranges(missing)})
		}
	}

	return gaps
}

// countRead は、行を受け取ったファイルのうち、excluded とその配下を除いた数を返します。
// 画像のように行の無い結果は数えません。
func countRead(root string, readings map[string]map[string]reading, excluded []string) int {
	count := 0
	for file, agents := range readings {
		if isExcluded(root, file, excluded) {
			continue
		}
		for _, r := range agents {
			if len(r) > 0 {
				count++

				break
			}
		}
	}

	return count
}

func isExcluded(root, file string, excluded []string) bool {
	for _, name := range excluded {
		if name == "" {
			continue
		}
		base := resolve(root, name)
		if file == base || strings.HasPrefix(file, base+string(filepath.Separator)) {
			return true
		}
	}

	return false
}

func splitLines(body string) []string {
	if body == "" {
		return nil
	}

	return strings.Split(strings.TrimSuffix(body, "\n"), "\n")
}

// missingLines は、受け取った内容が実物と一致しない行の番号を昇順で返します。番号だけでなく
// 内容も比べるので、途中で切り詰められた行も欠けとして現れます。
func missingLines(lines []string, r reading) []int {
	var missing []int
	for i, line := range lines {
		got, ok := r[i+1]
		if !ok || strings.TrimSuffix(got, "\r") != strings.TrimSuffix(line, "\r") {
			missing = append(missing, i+1)
		}
	}

	return missing
}

// ranges は、昇順の行番号を「1-3, 7」の形にまとめます。
func ranges(numbers []int) string {
	var parts []string
	for i := 0; i < len(numbers); {
		j := i
		for j+1 < len(numbers) && numbers[j+1] == numbers[j]+1 {
			j++
		}
		if i == j {
			parts = append(parts, strconv.Itoa(numbers[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", numbers[i], numbers[j]))
		}
		i = j + 1
	}

	return strings.Join(parts, ", ")
}

func render(total int, gaps []gap, costUSD *float64) string {
	var body strings.Builder
	body.WriteString(renderCost(costUSD))
	fmt.Fprintf(&body, "- 最後まで読まれた文書: %d / %d\n", total-len(gaps), total)
	if len(gaps) > 0 {
		body.WriteString("\n最後まで読まれたことを確認できない文書（確認できない行）:\n\n")
		for _, g := range gaps {
			fmt.Fprintf(&body, "- `%s` (%s)\n", g.path, g.lines)
		}
	}

	return body.String()
}

func renderCost(costUSD *float64) string {
	if costUSD == nil {
		return "- 費用: 記録なし\n"
	}

	return fmt.Sprintf("- 費用: %.2f USD（ツールによる見積もり）\n", *costUSD)
}

// publish は、報告をログへ出し、destination があればそこへも追記します。
func publish(destination, body string) error {
	log.Print(body)
	if destination == "" {
		return nil
	}

	file, err := os.OpenFile(destination, os.O_APPEND|os.O_WRONLY|os.O_CREATE, summaryFileMode) //nolint:gosec // 宛先は Actions が渡す固定の環境変数
	if err != nil {
		return xerrors.Wrap(err, "job summary を開けません")
	}
	defer func() { _ = file.Close() }()

	if _, err := io.WriteString(file, "## graphify document coverage\n\n"+body+"\n"); err != nil {
		return xerrors.Wrap(err, "job summary へ書けません")
	}

	return nil
}
