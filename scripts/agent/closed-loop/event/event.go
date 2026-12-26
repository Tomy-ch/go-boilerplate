// Package event は、Claude と Codex のセッション記録を、同じ形のイベントへ正規化します。
//
// 記録から取れない値は nil で表します。0 や false は「観測して、無かった」を意味します。
package event

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	// Claude は、Claude Code の記録です。
	Claude Client = "claude"
	// Codex は、Codex の記録です。
	Codex Client = "codex"
)

const (
	// KindPrompt は、発話です。
	KindPrompt Kind = "prompt"
	// KindToolCall は、スキル以外のツールの呼び出しです。
	KindToolCall Kind = "tool_call"
	// KindToolResult は、ツールの結果です。
	KindToolResult Kind = "tool_result"
	// KindSkillInvoke は、スキルの呼び出しです。
	KindSkillInvoke Kind = "skill_invoke"
	// KindInterrupt は、人による中断です。
	KindInterrupt Kind = "interrupt"
	// KindCompact は、文脈の圧縮です。
	KindCompact Kind = "compact"
)

// Client は、記録を書いたクライアントです。
type Client string

// Kind は、イベントの種別です。
type Kind string

// Event は、クライアントに依らない 1 件のイベントです。
type Event struct {
	Client Client
	Kind   Kind
	// At は、epoch 秒です。
	At        int64
	SessionID *string
	Branch    *string
	// Cwd は、作業した場所です。Claude の記録だけが持ちます。
	Cwd   *string
	Skill *string
	// OK は、KindToolResult の成否です。
	OK *bool
	// Text は、KindPrompt の本文です。Codex では、利用者の発話と確かめられる記録だけが持ちます。
	Text *string
	// Human は、KindPrompt を人が打ったと記録が示すかどうかです。
	Human *bool
}

// Parse は、記録の 1 行をイベントにします。1 行は複数のイベントを含むことがあります。
// 2 つ目の戻り値は、行を読み切れたかどうかです。JSON のオブジェクトでない行と、イベントを含むのに
// 時刻を読めない行は false で、イベントを返しません。
func Parse(client Client, line string) ([]Event, bool) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil || raw == nil {
		return nil, false
	}

	parse := claudeEvents
	if client == Codex {
		parse = codexEvents
	}

	timestamp := as[string](raw["timestamp"])

	at, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return nil, len(parse(raw, 0)) == 0
	}

	return parse(raw, at.Unix()), true
}

func as[T any](v any) T {
	t, _ := v.(T)

	return t
}

func stringOf(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}

	return &s
}

// textBlocks は、content の text のブロックの本文を返します。
func textBlocks(content any) []string {
	var texts []string

	for _, part := range as[[]any](content) {
		block := as[map[string]any](part)
		if text := stringOf(block["text"]); block["type"] == "text" && text != nil {
			texts = append(texts, *text)
		}
	}

	return texts
}

// joined は、texts を改行でつなぎます。1 つも無ければ nil を返します。
func joined(texts []string) *string {
	if len(texts) == 0 {
		return nil
	}

	return new(strings.Join(texts, "\n"))
}
