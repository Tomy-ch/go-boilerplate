package weekly

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
)

const (
	evidenceHeading = "## 根拠"
	noFinding       = "該当なし"
	// maxIndent は、見出しとみなす行の頭の空白の数の上限です。
	maxIndent = 3
)

// codeFencePattern は、コードの囲みの行を、記号と、その後ろに分けます。
var codeFencePattern = regexp.MustCompile("^\\s*(```+|~~~+)(.*)$")

const promptIntro = `以下は、AI 開発セッションごとに記録された Feedback Issue です。
これらを**関心ごと**にまとめ直してください。

まとめる軸は「どのブランチで起きたか」ではなく「何が問題か」です。同じ問題が別の
ブランチに現れているなら 1 つにまとめ、1 つのブランチから別々の問題が出ているなら分けます。

`

const promptOutput = `## 出力

関心ごとに次の形で並べてください。関心の数は決めうちせず、材料から素直に切れる数にします。

## <関心を一行で言い表した見出し>
sources: <根拠にした Feedback Issue の番号をカンマ区切りで>
kinds: <その関心の分類をカンマ区切りで。根拠にした Issue の「分類」にあるものから 1 つ以上>
<その関心の説明と、取りうる対応。日本語で>

書き方:
- 見出しは対象（skill / rule / doc / ci / tool）が分かる言い方にする。
- 材料から読み取れないことは書かない。1 件の Issue にしか根拠が無い関心も、それはそれで 1 つ。
- 無理にまとめない。関係の無いものを 1 つにすると、レトロがどちらにも着手できなくなる。`

var (
	errUnsupported = xerrors.New("統合: 根拠が裏付ける分類の無い関心があります")
	errRefused     = xerrors.New("統合: 公開できない文があるので、GitHub に書かずに止めました。もう一度動かすと答えを作り直します。同じ所で止まるなら、元 Issue の節を直してください")
	errNoConcern   = xerrors.New("統合: 関心へ分解できませんでした")
)

var evidencePattern = regexp.MustCompile(`^- #(\d+)\s*$`)

// Concern は、モデルが切り出した関心です。
type Concern struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// Sources は、根拠にした Feedback Issue の番号です。
	Sources []int `json:"sources"`
	// Kinds は、根拠の Feedback Issue のどれかが持つ分類です。
	Kinds []issue.Kind `json:"kinds"`
}

// Source は、統合の材料にする Feedback Issue です。
type Source struct {
	Number   int
	Kinds    []issue.Kind
	Branch   string
	Sections map[string]string
}

// concernBlock は、答えの見出し 1 つ分です。
type concernBlock struct {
	title   string
	sources []int
	kinds   []string
	lines   []string
}

// publishable は、題と説明を公開できる形に直した関心を返します。公開できないものがあれば、それぞれの理由を返します。
func (c Concern) publishable() (Concern, []string) {
	var (
		reasons []string
		refusal reading.Refusal
	)

	if c.Title, refusal = reading.Publishable(c.Title); refusal != reading.Accepted {
		reasons = append(reasons, "題: "+string(refusal))
	}

	if c.Body, refusal = reading.Publishable(c.Body); refusal != reading.Accepted {
		reasons = append(reasons, "説明: "+string(refusal))
	}

	return c, reasons
}

// HasFinding は、節に所見が書かれているかどうかを返します。空か「該当なし」で始まる節は偽です。
func HasFinding(text string) bool {
	return text != "" && !strings.HasPrefix(text, noFinding)
}

// Sources は、開いていて改善案のある Feedback Issue を、材料にするものと、分類が無くて材料にできないものに
// 分けます。観測を読めない Issue は、どちらにも入りません。
func Sources(issues []Issue) ([]Source, []Source) {
	var targets, unclassified []Source

	for _, item := range issues {
		observation, sections := issue.ParseObservation(item.Body), issue.ParseSections(item.Body)
		if item.State == stateClosed || observation == nil || !HasFinding(sections[issue.Improvement]) {
			continue
		}

		source := Source{Number: item.Number, Kinds: item.kinds(), Branch: observation.Branch, Sections: sections}
		if len(source.Kinds) == 0 {
			unclassified = append(unclassified, source)
		} else {
			targets = append(targets, source)
		}
	}

	return targets, unclassified
}

// Prompt は、材料を関心ごとにまとめ直すよう、モデルに求める文です。
func Prompt(targets []Source) string {
	var b strings.Builder

	b.WriteString(promptIntro)

	for _, target := range targets {
		names := make([]string, 0, len(target.Kinds))
		for _, kind := range target.Kinds {
			names = append(names, string(kind))
		}

		b.WriteString("## Feedback #" + strconv.Itoa(target.Number) + "\n分類: " + strings.Join(names, ", ") + "\n")

		if target.Branch != "" {
			b.WriteString("ブランチ: " + target.Branch + "\n")
		}

		for _, name := range issue.SectionNames {
			if text := target.Sections[name]; HasFinding(text) {
				b.WriteString("### " + name + "\n" + text + "\n")
			}
		}

		b.WriteString("\n")
	}

	b.WriteString(promptOutput)

	return b.String()
}

// ParseConcerns は、モデルの答えから、targets に根拠がある関心を返します。ほかの根拠は除き、根拠の残る関心が無ければ
// 失敗します。残った関心に、根拠が裏付ける分類が無いか、公開できない題か説明があれば、全体を失敗させます。
// 関心ごとの失敗には、答えの中の順番と根拠の番号を示し、題と説明は含めません。
func ParseConcerns(output string, targets []Source) ([]Concern, error) {
	var (
		concerns             []Concern
		unsupported, refused []string
	)

	for i, block := range splitConcerns(output) {
		sources := slices.DeleteFunc(block.sources, func(number int) bool {
			return !slices.ContainsFunc(targets, func(t Source) bool { return t.Number == number })
		})
		if len(sources) == 0 {
			continue
		}

		place := "関心 " + strconv.Itoa(i+1) + " (元 Issue " + References(sources) + ")"

		kinds := supportedKinds(block.kinds, sources, targets)
		if len(kinds) == 0 {
			unsupported = append(unsupported, place)
		}

		concern, reasons := Concern{
			Title: block.title, Body: strings.Join(block.lines, "\n"), Sources: sources, Kinds: kinds,
		}.publishable()
		if len(reasons) > 0 {
			refused = append(refused, place+" "+strings.Join(reasons, "、"))
		}

		concerns = append(concerns, concern)
	}

	var failures []error
	if len(refused) > 0 {
		failures = append(failures, xerrors.Wrap(errRefused, strings.Join(refused, " / ")))
	}

	if len(unsupported) > 0 {
		failures = append(failures, xerrors.Wrap(errUnsupported, strings.Join(unsupported, " / ")))
	}

	if len(failures) > 0 {
		return nil, xerrors.Join(failures...)
	}

	if len(concerns) == 0 {
		return nil, errNoConcern
	}

	return concerns, nil
}

// splitConcerns は、答えを H2 の見出しごとに分けます。題の無い見出しも 1 つに数えます。コードの囲みの中は、説明として
// そのまま残します。
func splitConcerns(output string) []concernBlock {
	var blocks []concernBlock

	lines := strings.Split(output, "\n")

	for i := 0; i < len(lines); i++ {
		raw := lines[i]

		if end := codeEnd(lines[i:]); end > 0 && len(blocks) > 0 {
			block := &blocks[len(blocks)-1]
			block.lines = append(block.lines, lines[i:i+end]...)
			i += end - 1

			continue
		}

		if title, ok := concernTitle(raw); ok {
			blocks = append(blocks, concernBlock{title: title})

			continue
		}

		if len(blocks) == 0 {
			continue
		}

		block, line := &blocks[len(blocks)-1], strings.TrimSpace(raw)

		if list, ok := strings.CutPrefix(line, "sources:"); ok {
			block.sources = numbersIn(list)
		} else if list, ok := strings.CutPrefix(line, "kinds:"); ok {
			block.kinds = namesIn(list)
		} else {
			block.lines = append(block.lines, strings.TrimRightFunc(raw, unicode.IsSpace))
		}
	}

	return blocks
}

// codeEnd は、lines の先頭から始まるコードの囲みの行の数です。囲みで始まらないか、囲みが閉じていなければ 0 です。
func codeEnd(lines []string) int {
	opening := codeFencePattern.FindStringSubmatch(lines[0])
	if opening == nil || (opening[1][0] == '`' && strings.Contains(opening[2], "`")) {
		return 0
	}

	for end := 1; end < len(lines); end++ {
		closing := codeFencePattern.FindStringSubmatch(lines[end])
		if closing != nil && strings.HasPrefix(closing[1], opening[1]) && strings.TrimSpace(closing[2]) == "" {
			return end + 1
		}
	}

	return 0
}

func concernTitle(line string) (string, bool) {
	text := strings.TrimLeft(line, " ")
	indent := len(line) - len(text)

	rest, marked := strings.CutPrefix(text, "##")
	title := strings.TrimSpace(rest)

	if marked && title == "" {
		return "", indent <= maxIndent
	}

	if indent == 0 {
		return issue.Heading(line)
	}

	if indent > maxIndent || !marked || strings.TrimLeft(rest, " \t") == rest {
		return "", false
	}

	return title, true
}

func numbersIn(list string) []int {
	var numbers []int

	for _, name := range namesIn(list) {
		if number, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(name, "#"))); err == nil {
			numbers = append(numbers, number)
		}
	}

	return numbers
}

func namesIn(list string) []string {
	names := strings.Split(list, ",")
	for i, name := range names {
		names[i] = strings.TrimSpace(name)
	}

	return names
}

// supportedKinds は、根拠の Issue が持つ分類のうち、モデルが挙げたものを、材料に現れる順に返します。
func supportedKinds(named []string, sources []int, targets []Source) []issue.Kind {
	var kinds []issue.Kind

	for _, target := range targets {
		if !slices.Contains(sources, target.Number) {
			continue
		}

		for _, kind := range target.Kinds {
			if slices.Contains(named, string(kind)) && !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
	}

	return kinds
}

func integrationBody(c Concern) string {
	var b strings.Builder

	b.WriteString("<!-- 週次の統合機構が作成しました。根拠は下の Feedback Issue です -->\n\n")
	b.WriteString(c.Body + "\n\n" + evidenceHeading + "\n")

	for _, number := range c.Sources {
		b.WriteString("\n- #" + strconv.Itoa(number))
	}

	return b.String()
}

// sourcesIn は、統合 Issue の本文の、最後の根拠の一覧にある番号を返します。
func sourcesIn(body string) []int {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")

	var numbers []int

	for i, line := range slices.Backward(lines) {
		if line != evidenceHeading {
			continue
		}

		for _, line := range lines[i+1:] {
			if strings.HasPrefix(line, "#") {
				break
			}

			if m := evidencePattern.FindStringSubmatch(line); m != nil {
				if number, err := strconv.Atoi(m[1]); err == nil {
					numbers = append(numbers, number)
				}
			}
		}

		break
	}

	return numbers
}

// rollupComment は、元 Issue に残す、畳んだ先を示す文です。
func rollupComment(destinations []int) string {
	return "週次の統合で " + References(destinations) + " へ畳みました。この Issue の観測はそこで扱います。"
}
