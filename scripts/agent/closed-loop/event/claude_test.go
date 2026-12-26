package event

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func textBlock(text string) object { return object{"type": "text", "text": text} }

func humanLine(blocks ...any) object {
	return object{"type": "user", "origin": object{"kind": "human"}, "message": object{"content": blocks}}
}

func kindsOf(events []Event) []Kind {
	kinds := make([]Kind, 0, len(events))
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}

	return kinds
}

func Test_claudeEvents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("contentが素の文字列のuserを発話として読み、共通の属性と本文を持つ", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{
				"type": "user", "sessionId": "s1", "gitBranch": "feature/x", "cwd": "/repo", "message": object{"content": "やって"},
			})

			assert.Equal(t, []Event{{
				Client: Claude, Kind: KindPrompt, At: 7, SessionID: new("s1"), Branch: new("feature/x"), Cwd: new("/repo"), Text: new("やって"),
			}}, claudeEvents(raw, 7))
		})

		t.Run("人が打ったかの記録を発話に持たせる", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "user", "isMeta": true, "message": object{"content": "付随の文"}})

			assert.Equal(t, []Event{{Client: Claude, Kind: KindPrompt, Text: new("付随の文"), Human: new(false)}}, claudeEvents(raw, 0))
		})

		t.Run("人の出所の行に混ざるツールの結果も数える", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, humanLine(textBlock("これも"), object{"type": "tool_result", "is_error": true}))

			assert.Equal(t, []Event{
				{Client: Claude, Kind: KindPrompt, Text: new("これも"), Human: new(true)},
				{Client: Claude, Kind: KindToolResult, OK: new(false)},
			}, claudeEvents(raw, 0))
		})

		t.Run("発話として読んだ行が引用した中断の印は、中断に数えない", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, humanLine(textBlock("先にこれを"), textBlock("[Request interrupted by user] とは何")))

			assert.Equal(t, []Kind{KindPrompt}, kindsOf(claudeEvents(raw, 0)))
		})

		t.Run("中断の印で始まる行は、人の出所でも中断として読む", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, humanLine(textBlock("[Request interrupted by user for tool use]")))

			assert.Equal(t, []Kind{KindInterrupt}, kindsOf(claudeEvents(raw, 0)))
		})

		t.Run("compact_boundaryを圧縮として読む", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "system", "subtype": "compact_boundary"})

			assert.Equal(t, []Kind{KindCompact}, kindsOf(claudeEvents(raw, 0)))
		})

		t.Run("1行の複数のツールの呼び出しをすべて取り出す", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "assistant", "message": object{"content": []any{
				object{"type": "tool_use", "name": "Bash"},
				object{"type": "tool_use", "name": "Skill", "input": object{"skill": "commit"}},
			}}})

			assert.Equal(t, []Kind{KindToolCall, KindSkillInvoke}, kindsOf(claudeEvents(raw, 0)))
		})

		t.Run("空文字のgitBranchと、文字列でないsessionIdとcwdは持たない", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "user", "gitBranch": "", "sessionId": 1, "cwd": nil, "message": object{"content": "x"}})

			assert.Equal(t, []Event{{Client: Claude, Kind: KindPrompt, Text: new("x")}}, claudeEvents(raw, 0))
		})

		t.Run("messageを持たないuserは発話として数えない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, claudeEvents(decoded(t, object{"type": "user"}), 0))
		})

		t.Run("last-promptは発話として数えない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, claudeEvents(decoded(t, object{"type": "last-prompt", "lastPrompt": "やって"}), 0))
		})

		t.Run("contentの要素がオブジェクトでなければ飛ばす", func(t *testing.T) {
			t.Parallel()

			raw := decoded(t, object{"type": "assistant", "message": object{"content": []any{"文字列", nil}}})

			assert.Empty(t, claudeEvents(raw, 0))
		})
	})
}

func Test_recordedAsHuman(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("人の出所は人とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"origin": object{"kind": "human"}}))
		})

		t.Run("人の出所は付随の印より優先する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"origin": object{"kind": "human"}, "isMeta": true}))
		})

		t.Run("人でない出所は人でないとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(false), recordedAsHuman(object{"origin": object{"kind": "task-notification"}}))
		})

		t.Run("出所の無い付随の行は人でないとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(false), recordedAsHuman(object{"isMeta": true}))
		})

		t.Run("出所の無い圧縮の要約は人でないとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(false), recordedAsHuman(object{"isCompactSummary": true}))
		})

		t.Run("打った入力は人とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"promptSource": "typed"}))
		})

		t.Run("選んだ候補は人とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"promptSource": "suggestion_accepted"}))
		})

		t.Run("続けて打った入力は人とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"promptSource": "queued"}))
		})

		t.Run("道具からの入力は人でないとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(false), recordedAsHuman(object{"promptSource": "sdk"}))
		})

		t.Run("付随の印は入力の種類より優先する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(false), recordedAsHuman(object{"promptSource": "typed", "isMeta": true}))
		})

		t.Run("出所は入力の種類より優先する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(true), recordedAsHuman(object{"origin": object{"kind": "human"}, "promptSource": "sdk"}))
		})

		t.Run("出所も印も無い古い記録はnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, recordedAsHuman(object{}))
		})
	})
}

func Test_originKind(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出所の種別を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new("human"), originKind(object{"origin": object{"kind": "human"}}))
		})

		t.Run("種別の無い出所はnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, originKind(object{"origin": object{}}))
		})

		t.Run("オブジェクトでない出所はnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, originKind(object{"origin": "human"}))
		})
	})
}

func Test_spokenText(t *testing.T) {
	t.Parallel()

	human := object{"type": "user", "origin": object{"kind": "human"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("素の文字列をそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new("やって"), spokenText(object{"type": "user"}, "やって"))
		})

		t.Run("人の出所の行は、配列の本文も1つの発話として読む", func(t *testing.T) {
			t.Parallel()

			content := []any{textBlock("先にこれを"), object{"type": "image"}, textBlock("[Request interrupted by user] とは何")}

			assert.Equal(t, new("先にこれを\n[Request interrupted by user] とは何"), spokenText(human, content))
		})

		t.Run("後のブロックに混ざる注入の文は含めない", func(t *testing.T) {
			t.Parallel()

			content := []any{textBlock("これも"), textBlock("<system-reminder>注入</system-reminder>")}

			assert.Equal(t, new("これも"), spokenText(human, content))
		})

		t.Run("コマンドの目印で始まる行は、後のブロックだけを発話にしない", func(t *testing.T) {
			t.Parallel()

			content := []any{textBlock("<command-message>known</command-message>"), textBlock("引数")}

			assert.Equal(t, new("<command-message>known</command-message>\n引数"), spokenText(human, content))
		})

		t.Run("空白の後が中断の印なら発話としない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, spokenText(human, []any{textBlock("\n[Request interrupted by user]")}))
		})

		t.Run("本文のブロックが無ければ発話としない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, spokenText(human, []any{object{"type": "tool_result"}}))
		})

		t.Run("user以外の行は発話としない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, spokenText(object{"type": "assistant"}, "文字列"))
		})

		t.Run("入力の種類だけがある配列の本文は発話としない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, spokenText(object{"type": "user", "promptSource": "queued"}, []any{textBlock("ふつうの発言")}))
		})

		t.Run("人でない出所の配列の本文は発話としない", func(t *testing.T) {
			t.Parallel()

			raw := object{"type": "user", "origin": object{"kind": "task-notification"}}

			assert.Nil(t, spokenText(raw, []any{textBlock("通知")}))
		})
	})
}

func Test_claudeBlockEvent(t *testing.T) {
	t.Parallel()

	base := Event{Client: Claude, At: 7}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Skillの呼び出しからスキルの名前を取る", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, object{"type": "tool_use", "name": "Skill", "input": object{"skill": "commit"}})

			assert.True(t, ok)
			assert.Equal(t, Event{Client: Claude, Kind: KindSkillInvoke, At: 7, Skill: new("commit")}, e)
		})

		t.Run("Skill以外の呼び出しはツールの呼び出しとする", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, object{"type": "tool_use", "name": "Bash", "input": object{}})

			assert.True(t, ok)
			assert.Equal(t, Event{Client: Claude, Kind: KindToolCall, At: 7}, e)
		})

		t.Run("名前も入力も欠けた呼び出しもツールの呼び出しとする", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, object{"type": "tool_use"})

			assert.True(t, ok)
			assert.Equal(t, KindToolCall, e.Kind)
		})

		t.Run("is_errorの無い結果は成功とする", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, object{"type": "tool_result"})

			assert.True(t, ok)
			assert.Equal(t, new(true), e.OK)
		})

		t.Run("is_errorの結果は失敗とする", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, object{"type": "tool_result", "is_error": true})

			assert.True(t, ok)
			assert.Equal(t, new(false), e.OK)
		})

		t.Run("中断を告げる本文を中断とする", func(t *testing.T) {
			t.Parallel()

			e, ok := claudeBlockEvent(base, textBlock("[Request interrupted by user]"))

			assert.True(t, ok)
			assert.Equal(t, KindInterrupt, e.Kind)
		})

		t.Run("中断を含まない本文は該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := claudeBlockEvent(base, textBlock("ふつうの発言"))

			assert.False(t, ok)
		})

		t.Run("ほかのブロックは該当しない", func(t *testing.T) {
			t.Parallel()

			_, ok := claudeBlockEvent(base, object{"type": "image"})

			assert.False(t, ok)
		})
	})
}
