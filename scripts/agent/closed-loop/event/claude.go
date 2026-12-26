package event

import "strings"

const interruptMark = "Request interrupted by user"

// claudeEvents は、Claude の記録の 1 行をイベントにします。
//
// last-prompt は発話として読みません。再開のために同じ入力が何度も書き戻され、時刻も持たないためです。
func claudeEvents(raw map[string]any, at int64) []Event {
	base := Event{Client: Claude, At: at, SessionID: stringOf(raw["sessionId"]), Cwd: stringOf(raw["cwd"])}
	if branch := stringOf(raw["gitBranch"]); branch != nil && *branch != "" {
		base.Branch = branch
	}

	if raw["subtype"] == "compact_boundary" {
		base.Kind = KindCompact

		return []Event{base}
	}

	content := as[map[string]any](raw["message"])["content"]
	text := spokenText(raw, content)

	var events []Event

	if text != nil {
		spoken := base
		spoken.Kind, spoken.Text, spoken.Human = KindPrompt, text, recordedAsHuman(raw)
		events = append(events, spoken)
	}

	for _, block := range as[[]any](content) {
		e, ok := claudeBlockEvent(base, as[map[string]any](block))
		if !ok || (text != nil && e.Kind == KindInterrupt) {
			continue
		}

		events = append(events, e)
	}

	return events
}

// recordedAsHuman は、発話を人が打ったかを記録の欄から読みます。欄が無ければ nil を返します。
func recordedAsHuman(raw map[string]any) *bool {
	if kind := originKind(raw); kind != nil {
		return new(*kind == "human")
	}

	if raw["isMeta"] == true || raw["isCompactSummary"] == true {
		return new(false)
	}

	source := stringOf(raw["promptSource"])
	if source == nil {
		return nil
	}

	switch *source {
	case "typed", "suggestion_accepted", "queued":
		return new(true)
	default:
		return new(false)
	}
}

func originKind(raw map[string]any) *string {
	return stringOf(as[map[string]any](raw["origin"])["kind"])
}

// spokenText は、発話の本文を返します。発話でない行は nil です。
//
// 処理中に続けて打った発話の content は配列で、中断の印やツールの結果と同じ形になります。そのため配列は、
// 人の出所がある行だけを発話として読みます。
func spokenText(raw map[string]any, content any) *string {
	if raw["type"] != "user" {
		return nil
	}

	if text := stringOf(content); text != nil {
		return text
	}

	if kind := originKind(raw); kind == nil || *kind != "human" {
		return nil
	}

	var spoken []string

	for i, block := range textBlocks(content) {
		if i == 0 || !startsInjected(block) {
			spoken = append(spoken, block)
		}
	}

	text := joined(spoken)
	if text != nil && strings.HasPrefix(trimStart(*text), "["+interruptMark) {
		return nil
	}

	return text
}

// claudeBlockEvent は、content のブロック 1 つをイベントにします。2 つ目の戻り値は、該当したかどうかです。
func claudeBlockEvent(base Event, block map[string]any) (Event, bool) {
	switch block["type"] {
	case "tool_use":
		base.Kind = KindToolCall
		base.Skill = stringOf(as[map[string]any](block["input"])["skill"])

		if block["name"] == "Skill" {
			base.Kind = KindSkillInvoke
		}
	case "tool_result":
		base.Kind = KindToolResult
		base.OK = new(block["is_error"] != true)
	case "text":
		if !strings.Contains(as[string](block["text"]), interruptMark) {
			return Event{}, false
		}

		base.Kind = KindInterrupt
	default:
		return Event{}, false
	}

	return base, true
}
