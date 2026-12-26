// Package issue は、Feedback Issue の本文とラベルを読みます。
package issue

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	fence      = "```"
	blockStart = fence + "yaml closed-loop"
)

var (
	scalarPattern = regexp.MustCompile(`^([a-z_]+):\s*(.+)$`)
	phasePattern  = regexp.MustCompile(`from:\s*(\S+?),\s*to:\s*(\S+?),\s*sec:\s*(-?\d+)`)
)

// Observation は、本文の観測ブロックのうち、週次の集計が使う項目です。観測できなかった項目は空か nil です。
type Observation struct {
	Branch       string
	PR           *int
	Phases       []Phase
	ToolCalls    *int
	ToolFailures *int
	Interrupts   *int
}

// Phase は、窓のフェーズの区間です。打刻の順が宣言の順と逆なら、Sec は負です。
type Phase struct {
	From string
	To   string
	Sec  int
}

// ParseObservation は、本文の最初の観測ブロックを読みます。ブロックが無いか閉じていない場合と、窓の ID か
// クライアントが無い場合は nil です。
func ParseObservation(body string) *Observation {
	_, rest, found := strings.Cut(body, blockStart)
	if !found {
		return nil
	}

	block, _, closed := strings.Cut(rest, fence)
	if !closed {
		return nil
	}

	scalars, phases := readBlock(block)
	if scalars["window_id"] == "" || scalars["client"] == "" {
		return nil
	}

	return &Observation{
		Branch:       scalars["branch"],
		PR:           integer(scalars["pr"]),
		Phases:       phases,
		ToolCalls:    integer(scalars["tool_calls"]),
		ToolFailures: integer(scalars["tool_failures"]),
		Interrupts:   integer(scalars["interrupts"]),
	}
}

// readBlock は、ブロックの行を、値とフェーズに分けます。形の合わない行は落とします。
func readBlock(block string) (map[string]string, []Phase) {
	scalars, phases, inPhases := map[string]string{}, []Phase{}, false

	for raw := range strings.SplitSeq(block, "\n") {
		line := strings.TrimRightFunc(raw, unicode.IsSpace)

		switch {
		case line == "phases:" || line == "skills:":
			inPhases = line == "phases:"
		case inPhases && strings.HasPrefix(line, "  - "):
			if phase, ok := parsePhase(line); ok {
				phases = append(phases, phase)
			}
		default:
			if m := scalarPattern.FindStringSubmatch(line); m != nil {
				inPhases = false
				scalars[m[1]] = strings.TrimSpace(m[2])
			}
		}
	}

	return scalars, phases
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
