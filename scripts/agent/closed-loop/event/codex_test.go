package event

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_codexEvents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("event_msgを読み、共通の属性を持つ", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "event_msg", "payload": object{"type": "user_message", "session_id": "c1"}})

			assert.Equal(t, []Event{{Client: Codex, Kind: KindPrompt, At: 7, SessionID: new("c1")}}, codexEvents(raw, 7))
		})

		t.Run("Skillという名前の呼び出しも、スキルの呼び出しにはしない", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "response_item", "payload": object{"type": "custom_tool_call", "name": "Skill"}})

			assert.Equal(t, []Event{{Client: Codex, Kind: KindToolCall, At: 7}}, codexEvents(raw, 7))
		})

		t.Run("payloadの無いevent_msgは空になる", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, codexEvents(decoded(t, object{"type": "event_msg"}), 0))
		})

		t.Run("payloadの無いresponse_itemは空になる", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, codexEvents(decoded(t, object{"type": "response_item"}), 0))
		})

		t.Run("扱わない種別の行は空になる", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, codexEvents(decoded(t, object{"type": "turn_context", "payload": object{"type": "user_message"}}), 0))
		})
	})
}

func Test_codexMessage(t *testing.T) {
	t.Parallel()

	base := Event{Client: Codex, At: 7}
	untold := Event{Client: Codex, Kind: KindPrompt, At: 7}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UserMessageの完了を本文付きの発話として読む", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, userMessage([]any{textBlock("違う、合成の発話です")}))

			assert.True(t, ok)
			assert.Equal(t, Event{Client: Codex, Kind: KindPrompt, At: 7, Text: new("違う、合成の発話です")}, e)
		})

		t.Run("text以外の内容のUserMessageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, userMessage([]any{object{"type": "image", "url": "合成の添付です"}}))

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("オブジェクトでない内容のUserMessageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, userMessage([]any{"合成の発話です"}))

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("textが文字列でないUserMessageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, userMessage([]any{object{"type": "text", "text": []any{"合成の発話です"}}}))

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("contentが配列でないUserMessageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, userMessage("合成の発話です"))

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("応答の完了は該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := codexMessage(base, object{"type": "item_completed", "item": object{"type": "AgentMessage"}})

			assert.False(t, ok)
		})

		t.Run("項目の無い完了は該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := codexMessage(base, object{"type": "item_completed"})

			assert.False(t, ok)
		})

		t.Run("plainのuser_messageは本文を持つ", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "user_message", "kind": "plain", "message": "違う、合成の発話です"})

			assert.True(t, ok)
			assert.Equal(t, new("違う、合成の発話です"), e.Text)
		})

		t.Run("kindの無いuser_messageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "user_message", "message": "合成の発話です"})

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("plain以外のuser_messageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "user_message", "kind": "environment_context", "message": "合成の注入文です"})

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("messageが文字列でないuser_messageは、本文の無い発話とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "user_message", "kind": "plain", "message": []any{"合成の発話です"}})

			assert.True(t, ok)
			assert.Equal(t, untold, e)
		})

		t.Run("turn_abortedを中断として読む", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "turn_aborted"})

			assert.True(t, ok)
			assert.Equal(t, KindInterrupt, e.Kind)
		})

		t.Run("context_compactedを圧縮として読む", func(t *testing.T) {
			t.Parallel()

			e, ok := codexMessage(base, object{"type": "context_compacted"})

			assert.True(t, ok)
			assert.Equal(t, KindCompact, e.Kind)
		})

		t.Run("ほかの種別は該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := codexMessage(base, object{"type": "token_count"})

			assert.False(t, ok)
		})
	})
}

func userMessage(content any) object {
	return object{"type": "item_completed", "item": object{"type": "UserMessage", "content": content}}
}

func Test_codexResponseItem(t *testing.T) {
	t.Parallel()

	base := Event{Client: Codex, At: 7}
	unknown := Event{Client: Codex, Kind: KindToolResult, At: 7}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("custom_tool_callをツールの呼び出しとして読む", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, object{"type": "custom_tool_call"})

			assert.True(t, ok)
			assert.Equal(t, KindToolCall, e.Kind)
		})

		t.Run("function_callもツールの呼び出しとして読む", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, object{"type": "function_call"})

			assert.True(t, ok)
			assert.Equal(t, KindToolCall, e.Kind)
		})

		t.Run("Script completedで始まる出力を成功とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, toolOutput([]any{object{"text": "Script completed\n"}}))

			assert.True(t, ok)
			assert.Equal(t, new(true), e.OK)
		})

		t.Run("Script failedで始まる出力を失敗とする", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, toolOutput([]any{object{"text": "Script failed\n"}}))

			assert.True(t, ok)
			assert.Equal(t, new(false), e.OK)
		})

		t.Run("文字列の出力からも成否を読み、発話の本文にはしない", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, object{"type": "function_call_output", "output": "Script failed"})

			assert.True(t, ok)
			assert.Equal(t, Event{Client: Codex, Kind: KindToolResult, At: 7, OK: new(false)}, e)
		})

		t.Run("どちらの書き出しでもない出力は成否を持たない", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, toolOutput([]any{object{"text": "なにか別の出力"}}))

			assert.True(t, ok)
			assert.Equal(t, unknown, e)
		})

		t.Run("要素がオブジェクトでない出力は成否を持たない", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, toolOutput([]any{"Script failed"}))

			assert.True(t, ok)
			assert.Equal(t, unknown, e)
		})

		t.Run("数値の出力は成否を持たない", func(t *testing.T) {
			t.Parallel()

			e, ok := codexResponseItem(base, toolOutput(1.0))

			assert.True(t, ok)
			assert.Equal(t, unknown, e)
		})

		t.Run("ユーザー役のメッセージの項目は該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := codexResponseItem(base, object{
				"type": "message", "role": "user", "content": []any{object{"type": "input_text", "text": "合成の注入文です"}},
			})

			assert.False(t, ok)
		})
	})
}

func toolOutput(output any) object {
	return object{"type": "custom_tool_call_output", "output": output}
}
