package report

import (
	"iter"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/event"
)

// Summary は、期間に掛かるセッションを畳んだ結果です。観測できない指標は nil です。
type Summary struct {
	Period   Period               `json:"period"`
	Sessions int                  `json:"sessions"`
	ByClient map[event.Client]int `json:"byClient"`
	// Prompts は、発話を観測できないセッションが 1 つでもあれば nil です。
	Prompts     *int `json:"prompts,omitempty"`
	ToolCalls   int  `json:"toolCalls"`
	Interrupts  int  `json:"interrupts"`
	Compactions int  `json:"compactions"`
	// ToolFailures は、観測できたセッションの合計です。
	ToolFailures *int `json:"toolFailures,omitempty"`
	// ToolFailureRate は、ToolFailures を ToolCalls で割った値です。
	ToolFailureRate *float64 `json:"toolFailureRate,omitempty"`
	// SkillCalls は、観測できたセッションの合計です。
	SkillCalls event.SkillCalls `json:"skillCalls,omitzero"`
	Branches   []string         `json:"branches"`
}

// WindowEvents は、窓に属するイベントと、それを畳んだ事実です。
type WindowEvents struct {
	Facts    event.Facts
	Sessions int
	Events   []event.Event
}

// Summarize は、期間に掛かるセッションを横断して畳みます。
func Summarize(all []event.Facts, period Period) Summary {
	s := Summary{Period: period, ByClient: map[event.Client]int{}, Branches: []string{}}
	prompts, failures := 0, 0
	missingPrompts, sawFailures := false, false

	for _, facts := range all {
		if !period.overlaps(facts) {
			continue
		}

		s.Sessions++
		s.ByClient[facts.Client]++
		s.ToolCalls += facts.ToolCalls
		s.Interrupts += facts.Interrupts
		s.Compactions += facts.Compactions
		s.Branches = append(s.Branches, facts.Branches...)
		s.SkillCalls = merge(s.SkillCalls, facts.SkillCalls)

		if facts.Prompts == nil {
			missingPrompts = true
		} else {
			prompts += *facts.Prompts
		}

		if facts.ToolFailures != nil {
			sawFailures = true
			failures += *facts.ToolFailures
		}
	}

	if !missingPrompts {
		s.Prompts = &prompts
	}

	if sawFailures {
		s.ToolFailures = &failures

		if s.ToolCalls > 0 {
			s.ToolFailureRate = new(float64(failures) / float64(s.ToolCalls))
		}
	}

	slices.Sort(s.Branches)
	s.Branches = slices.Compact(s.Branches)

	return s
}

// merge は、calls を total に足します。calls を観測できていなければ、total をそのまま返します。
func merge(total, calls event.SkillCalls) event.SkillCalls {
	if calls == nil {
		return total
	}

	if total == nil {
		total = event.SkillCalls{}
	}

	for _, call := range calls {
		total = total.Add(call.Name, call.Count)
	}

	return total
}

// parse は、記録の中身から読めたイベントを、書かれた順に 1 件ずつ渡します。
func parse(client event.Client, content string) iter.Seq[event.Event] {
	return func(yield func(event.Event) bool) {
		for line := range strings.SplitSeq(content, "\n") {
			parsed, _ := event.Parse(client, line)
			for _, e := range parsed {
				if !yield(e) {
					return
				}
			}
		}
	}
}

// Fold は、記録の中身 contents を、期間に入り belongs を満たすイベントだけに絞って畳みます。
// 読めない行は捨てます。belongs が nil なら、期間だけで絞ります。
func Fold(contents []string, period Period, client event.Client, belongs func(event.Event) bool) WindowEvents {
	events := []event.Event{}
	sessions := map[string]struct{}{}

	for i, content := range contents {
		for e := range parse(client, content) {
			if !period.Contains(e.At) || (belongs != nil && !belongs(e)) {
				continue
			}

			events = append(events, e)

			// Codex のイベントは識別子を持たないことがあるので、1 ファイルを 1 セッションと数える。
			if client == event.Codex {
				sessions[strconv.Itoa(i)] = struct{}{}
			} else if e.SessionID != nil {
				sessions[*e.SessionID] = struct{}{}
			}
		}
	}

	return WindowEvents{Facts: event.Summarize(client, events), Sessions: len(sessions), Events: events}
}
