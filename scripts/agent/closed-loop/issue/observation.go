// Package issue は、Feedback Issue の件名、本文、ラベルを書き、読み返します。
package issue

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go-boilerplate/scripts/agent/closed-loop/event"
)

const (
	// Missing は、帰属先を観測できなかったことを表します。
	Missing Attribution = "missing"
	// Ambiguous は、帰属先が 1 つに定まらないことを表します。
	Ambiguous Attribution = "ambiguous"
)

const (
	// SummaryDisabled は、要約しない指定だったことを表します。
	SummaryDisabled SummaryState = "disabled"
	// SummaryUnsupported は、要約の対象でないクライアントの窓であることを表します。
	SummaryUnsupported SummaryState = "unsupported"
	// SummaryMissing は、セッションの記録を読めなかったことを表します。
	SummaryMissing SummaryState = "missing"
	// SummaryNoCandidates は、要約の材料になる発話が無かったことを表します。
	SummaryNoCandidates SummaryState = "no-candidates"
	// SummaryFailed は、公開できる要約を得られなかったことを表します。
	SummaryFailed SummaryState = "failed"
)

const (
	// Fence は、観測ブロックの終わりの行です。
	Fence = "```"
	// BlockStart は、観測ブロックの始まりの行です。
	BlockStart = Fence + "yaml closed-loop"
)

const (
	phasesKey  = "phases:"
	skillsKey  = "skills:"
	noKinds    = "none"
	bodyNotice = "<!-- このブロックは機械が書き換えます。手で編集すると集計から外れます -->"
)

// SummaryStates は、SummaryState の全体です。
var SummaryStates = []SummaryState{
	SummaryDisabled, SummaryUnsupported, SummaryMissing, SummaryNoCandidates, SummaryFailed,
}

var (
	scalarPattern = regexp.MustCompile(`^([a-z_]+):\s*(.+)$`)
	phasePattern  = regexp.MustCompile(`from:\s*(\S+?),\s*to:\s*(\S+?),\s*sec:\s*(-?\d+)`)
	skillPattern  = regexp.MustCompile(`^\s+(\S+):\s*(\d+)$`)
)

// Attribution は、ブランチか PR を 1 つに決められなかった理由です。
type Attribution string

// SummaryState は、要約が無い理由です。
type SummaryState string

// Observation は、本文の観測ブロックです。観測できなかった項目は空か nil です。
type Observation struct {
	WindowID    string
	Client      string
	Branch      string
	BranchState Attribution
	PR          *int
	PRState     Attribution
	ParentIssue *int
	Kind        string
	OpenedAt    *int64
	ClosedAt    *int64
	Phases      []Phase
	// Sessions は、窓の期間に活動のあったセッションの数です。
	Sessions     *int
	Prompts      *int
	ToolCalls    *int
	ToolFailures *int
	Interrupts   *int
	SummaryState SummaryState
	// ModelKinds は、モデルが付けた分類です。空は、当てはまる分類が無かったことを表します。
	ModelKinds []Kind
	// DroppedSections は、公開前に落とした節の数です。
	DroppedSections *int
	Skills          event.SkillCalls
}

// Phase は、窓のフェーズの区間です。打刻の順が宣言の順と逆なら、Sec は負です。
type Phase struct {
	From string
	To   string
	Sec  int
}

type block struct {
	scalars map[string]string
	phases  []Phase
	skills  event.SkillCalls
}

// ParseObservation は、本文の最初の観測ブロックを読みます。ブロックが無いか閉じていない場合と、窓の ID か
// クライアントが無い場合は nil です。
func ParseObservation(body string) *Observation {
	_, rest, found := strings.Cut(body, BlockStart)
	if !found {
		return nil
	}

	content, _, closed := strings.Cut(rest, Fence)
	if !closed {
		return nil
	}

	b := readBlock(content)
	if b.scalars["window_id"] == "" || b.scalars["client"] == "" {
		return nil
	}

	return &Observation{
		WindowID:        b.scalars["window_id"],
		Client:          b.scalars["client"],
		Branch:          b.scalars["branch"],
		BranchState:     attribution(b.scalars["branch_state"]),
		PR:              integer(b.scalars["pr"]),
		PRState:         attribution(b.scalars["pr_state"]),
		ParentIssue:     integer(b.scalars["parent_issue"]),
		Kind:            b.scalars["kind"],
		OpenedAt:        epoch(b.scalars["opened_at"]),
		ClosedAt:        epoch(b.scalars["closed_at"]),
		Phases:          b.phases,
		Sessions:        integer(b.scalars["sessions"]),
		Prompts:         integer(b.scalars["prompts"]),
		ToolCalls:       integer(b.scalars["tool_calls"]),
		ToolFailures:    integer(b.scalars["tool_failures"]),
		Interrupts:      integer(b.scalars["interrupts"]),
		SummaryState:    summaryState(b.scalars["summary_state"]),
		ModelKinds:      modelKinds(b.scalars["model_kinds"]),
		DroppedSections: integer(b.scalars["dropped_sections"]),
		Skills:          b.skills,
	}
}

// Title は、Issue の件名です。
func (o Observation) Title() string {
	where := o.Branch
	if where == "" {
		where = o.Client
	}

	return "[feedback] " + where + " (" + o.WindowID + ")"
}

// Block は、観測ブロックです。観測できなかった項目の行は書きません。
func (o Observation) Block() string {
	lines := []string{BlockStart}
	text := func(key, value string) {
		if value != "" {
			lines = append(lines, key+": "+value)
		}
	}
	number := func(key string, value *int) {
		if value != nil {
			lines = append(lines, key+": "+strconv.Itoa(*value))
		}
	}
	instant := func(key string, value *int64) {
		if value != nil {
			lines = append(lines, key+": "+strconv.FormatInt(*value, 10))
		}
	}

	text("window_id", o.WindowID)
	text("client", o.Client)
	text("branch", o.Branch)
	text("branch_state", string(o.BranchState))
	number("pr", o.PR)
	text("pr_state", string(o.PRState))
	number("parent_issue", o.ParentIssue)
	text("kind", o.Kind)
	instant("opened_at", o.OpenedAt)
	instant("closed_at", o.ClosedAt)
	number("sessions", o.Sessions)
	number("prompts", o.Prompts)
	number("tool_calls", o.ToolCalls)
	number("tool_failures", o.ToolFailures)
	number("interrupts", o.Interrupts)
	text("summary_state", string(o.SummaryState))
	text("model_kinds", kindsText(o.ModelKinds))
	number("dropped_sections", o.DroppedSections)

	if len(o.Phases) > 0 {
		lines = append(lines, phasesKey)
		for _, p := range o.Phases {
			lines = append(lines, fmt.Sprintf("  - {from: %s, to: %s, sec: %d}", p.From, p.To, p.Sec))
		}
	}

	if o.Skills != nil {
		lines = append(lines, skillsKey)
		for _, call := range o.Skills {
			lines = append(lines, fmt.Sprintf("  %s: %d", call.Name, call.Count))
		}
	}

	return strings.Join(append(lines, Fence), "\n")
}

// Body は、観測ブロックの後に SectionNames の節を並べた本文です。sections に無い節は、見出しだけを置きます。
func (o Observation) Body(sections map[string]string) string {
	lead := []string{bodyNotice, o.Block(), ""}
	parts := append(make([]string, 0, len(lead)+len(SectionNames)), lead...)

	for _, name := range SectionNames {
		parts = append(parts, "## "+name+"\n"+sections[name]+"\n")
	}

	return strings.Join(parts, "\n")
}

// readBlock は、ブロックの行を読みます。形の合わない行は落とします。
func readBlock(content string) block {
	b, key := block{scalars: map[string]string{}, phases: []Phase{}}, ""

	for raw := range strings.SplitSeq(content, "\n") {
		line := strings.TrimRightFunc(raw, unicode.IsSpace)

		switch {
		case line == phasesKey:
			key = line
		case line == skillsKey:
			key = line

			if b.skills == nil {
				b.skills = event.SkillCalls{}
			}
		case key == phasesKey && strings.HasPrefix(line, "  - "):
			if phase, ok := parsePhase(line); ok {
				b.phases = append(b.phases, phase)
			}
		case key == skillsKey && strings.HasPrefix(line, "  "):
			b.readSkill(line)
		default:
			if m := scalarPattern.FindStringSubmatch(line); m != nil {
				key = ""
				b.scalars[m[1]] = strings.TrimSpace(m[2])
			}
		}
	}

	return b
}

// readSkill は、スキルの行を読みます。同じ名前が重なれば、後の回数が残ります。
func (b *block) readSkill(line string) {
	m := skillPattern.FindStringSubmatch(line)
	if m == nil {
		return
	}

	count, err := strconv.Atoi(m[2])
	if err != nil {
		return
	}

	if i := slices.IndexFunc(b.skills, func(call event.SkillCall) bool { return call.Name == m[1] }); i >= 0 {
		b.skills[i].Count = count

		return
	}

	b.skills = append(b.skills, event.SkillCall{Name: m[1], Count: count})
}

func parsePhase(line string) (Phase, bool) {
	m := phasePattern.FindStringSubmatch(line)
	if m == nil {
		return Phase{}, false
	}

	sec, err := strconv.Atoi(m[3])

	return Phase{From: m[1], To: m[2], Sec: sec}, err == nil
}

func integer(value string) *int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return nil
	}

	return &n
}

func epoch(value string) *int64 {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return nil
	}

	return &n
}

func attribution(value string) Attribution {
	if a := Attribution(value); a == Missing || a == Ambiguous {
		return a
	}

	return ""
}

func summaryState(value string) SummaryState {
	if s := SummaryState(value); slices.Contains(SummaryStates, s) {
		return s
	}

	return ""
}

func kindsText(kinds []Kind) string {
	if kinds == nil {
		return ""
	}

	if len(kinds) == 0 {
		return noKinds
	}

	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}

	return strings.Join(names, ",")
}

func modelKinds(value string) []Kind {
	switch value {
	case "":
		return nil
	case noKinds:
		return []Kind{}
	}

	var kinds []Kind
	for name := range strings.SplitSeq(value, ",") {
		kinds = append(kinds, Kind(name))
	}

	return kinds
}
