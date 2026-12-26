package event

import "strings"

// codexEvents は、Codex の記録の 1 行をイベントにします。スキルの呼び出しに当たる記録は無いので、
// KindSkillInvoke は返しません。
func codexEvents(raw map[string]any, at int64) []Event {
	payload := as[map[string]any](raw["payload"])
	base := Event{Client: Codex, At: at, SessionID: stringOf(payload["session_id"])}

	var (
		e  Event
		ok bool
	)

	switch raw["type"] {
	case "event_msg":
		e, ok = codexMessage(base, payload)
	case "response_item":
		e, ok = codexResponseItem(base, payload)
	}

	if !ok {
		return nil
	}

	return []Event{e}
}

// codexMessage は、event_msg をイベントにします。2 つ目の戻り値は、該当したかどうかです。
func codexMessage(base Event, payload map[string]any) (Event, bool) {
	switch payload["type"] {
	case "item_completed":
		item := as[map[string]any](payload["item"])
		if item["type"] != "UserMessage" {
			return Event{}, false
		}

		base.Kind = KindPrompt
		base.Text = joined(textBlocks(item["content"]))
	case "user_message":
		base.Kind = KindPrompt

		if payload["kind"] == "plain" {
			base.Text = stringOf(payload["message"])
		}
	case "turn_aborted":
		base.Kind = KindInterrupt
	case "context_compacted":
		base.Kind = KindCompact
	default:
		return Event{}, false
	}

	return base, true
}

// codexResponseItem は、response_item をイベントにします。2 つ目の戻り値は、該当したかどうかです。
//
// ツールの成否は、出力の本文の書き出しからしか分かりません。どちらの書き出しでもなければ OK は nil です。
func codexResponseItem(base Event, payload map[string]any) (Event, bool) {
	switch payload["type"] {
	case "custom_tool_call", "function_call":
		base.Kind = KindToolCall
	case "custom_tool_call_output", "function_call_output":
		base.Kind = KindToolResult

		text := as[string](payload["output"])
		if parts := as[[]any](payload["output"]); len(parts) > 0 {
			text = as[string](as[map[string]any](parts[0])["text"])
		}

		switch {
		case strings.HasPrefix(text, "Script failed"):
			base.OK = new(false)
		case strings.HasPrefix(text, "Script completed"):
			base.OK = new(true)
		}
	default:
		return Event{}, false
	}

	return base, true
}
