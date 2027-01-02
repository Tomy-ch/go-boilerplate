package reading

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/issue"
)

var kindsPattern = regexp.MustCompile(`^kinds:[` + spaces + `]*([^` + lineBreaks + `]*)$`)

// prompt は、観測と材料から要約を求める問いです。
func prompt(observation issue.Observation, candidates []candidate) string {
	lines := []string{
		"あなたは開発セッションの記録を読み、そこで何が摩擦になったかを言葉にする担当です。",
		"",
		"## 観測（決定論的に数えた値）",
		"",
	}
	lines = append(lines, observed(observation)...)
	lines = append(lines, "", "## 読解候補（機械が選んだ逐語の抜粋）", "")

	for _, c := range candidates {
		lines = append(lines, "- `"+string(c.reason)+"`", "  > "+c.text)
	}

	lines = append(lines,
		"",
		"## 出力",
		"",
		"次の見出しをこの順で出力し、各節を日本語で埋めてください。見出し以外の前置きや後書きは書かないこと。",
		"",
	)

	for _, name := range issue.SectionNames {
		lines = append(lines, "## "+name)
	}

	kinds := make([]string, 0, len(issue.Kinds))
	for _, kind := range issue.Kinds {
		kinds = append(kinds, string(kind))
	}

	return strings.Join(append(lines,
		"",
		"書き方:",
		"- `around-skill` はスキル呼び出しの前後の発話、`conversation` は選別の条件に当たらない通常の発話で、それ自体は摩擦の証拠ではない。",
		"- 読み取れないことは書かない。候補に根拠が無い節は「該当なし」とだけ書く。",
		"- どの節でも候補を逐語で引用せず、要旨を自分の言葉で書く。引用を含む節は破棄される。",
		"- Evidence には根拠の要旨か、このリポジトリの PR / コミットへの参照を置く。",
		"- Suggested Improvement は、対象（skill / rule / doc / ci / tool）と具体的な変更が特定できる場合だけ書く。",
		"- 呼び出し数、失敗数、経過時間や通常の承認だけでは改善の根拠にならない。根拠が無ければ Suggested Improvement と Evidence は「該当なし」とする。",
		"",
		"最後の行に、該当する分類をカンマ区切りで 1 行だけ出力してください。該当が無ければ空にすること。",
		"  kinds: "+strings.Join(kinds, " / ")+" のうち該当するもの",
	), "\n")
}

// observed は、観測できた項目だけを並べます。
func observed(o issue.Observation) []string {
	lines := []string{"窓 ID: " + o.WindowID, "クライアント: " + o.Client}
	if o.Branch != "" {
		lines = append(lines, "ブランチ: "+o.Branch)
	}

	for _, item := range []struct {
		name  string
		value *int
	}{
		{"人の発話", o.Prompts}, {"ツール呼び出し", o.ToolCalls}, {"ツール失敗", o.ToolFailures}, {"中断", o.Interrupts},
	} {
		if item.value != nil {
			lines = append(lines, fmt.Sprintf("%s: %d", item.name, *item.value))
		}
	}

	if len(o.Skills) > 0 {
		calls := make([]string, 0, len(o.Skills))
		for _, call := range o.Skills {
			calls = append(calls, fmt.Sprintf("%s %d", call.Name, call.Count))
		}

		lines = append(lines, "スキル呼び出し: "+strings.Join(calls, ", "))
	}

	for _, p := range o.Phases {
		lines = append(lines, fmt.Sprintf("フェーズ %s → %s: %d 秒", p.From, p.To, p.Sec))
	}

	return lines
}

// parseAnswer は、モデルの答えを節と分類に分けます。分類は、空でない最後の行だけから読みます。知らない見出しと分類、
// 秘密情報らしき形を含む節は落とします。
func parseAnswer(answer string) (map[string]string, []issue.Kind) {
	lines := strings.Split(answer, "\n")
	kinds := []issue.Kind{}

	for last, raw := range slices.Backward(lines) {
		if line := trim(raw); line != "" {
			if found, ok := parseKinds(line); ok {
				kinds, lines = found, lines[:last]
			}

			break
		}
	}

	sections := issue.ParseSections(strings.Join(lines, "\n"))
	for name, text := range sections {
		if LooksSecret(text) {
			delete(sections, name)
		}
	}

	return sections, kinds
}

// parseKinds は、分類の行を読みます。kinds: を省いた行は、分類の名前だけが並ぶときに限り、分類の行とみなします。
func parseKinds(line string) ([]issue.Kind, bool) {
	names, labeled := line, false
	if m := kindsPattern.FindStringSubmatch(line); m != nil {
		names, labeled = m[1], true
	}

	kinds := []issue.Kind{}

	for name := range strings.SplitSeq(names, ",") {
		kind := issue.Kind(trim(name))

		switch {
		case !slices.Contains(issue.Kinds, kind):
			if !labeled {
				return nil, false
			}
		case !slices.Contains(kinds, kind):
			kinds = append(kinds, kind)
		}
	}

	return kinds, true
}
