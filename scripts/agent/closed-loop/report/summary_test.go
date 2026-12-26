package report

import (
	"encoding/json"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testPeriod = Period{From: 100, To: 200}

type object = map[string]any

// inside は、testPeriod に収まる Claude のセッションの事実を、edit で変えて返します。
func inside(edit func(f *event.Facts)) event.Facts {
	facts := event.Facts{Client: event.Claude, StartedAt: new(int64(120)), EndedAt: new(int64(150)), Prompts: new(0)}
	edit(&facts)

	return facts
}

// rowAt は、epoch 秒 at の記録の 1 行を返します。
func rowAt(t *testing.T, at int64, fields object) string {
	t.Helper()

	fields["timestamp"] = time.Unix(at, 0).UTC().Format(time.RFC3339)
	line, err := json.Marshal(fields)
	require.NoError(t, err)

	return string(line)
}

func claudePrompt(t *testing.T, at int64, session string) string {
	t.Helper()

	return rowAt(t, at, object{"type": "user", "sessionId": session, "message": object{"content": "本文"}})
}

func codexRow(t *testing.T, at int64, kind string, payload object) string {
	t.Helper()

	return rowAt(t, at, object{"type": kind, "payload": payload})
}

func TestSummarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間に掛かるセッションだけを合計する", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(f *event.Facts) { f.Prompts, f.ToolCalls, f.ToolFailures = new(3), 8, new(2) }),
				inside(func(f *event.Facts) { f.Prompts, f.Interrupts, f.Compactions, f.ToolCalls = new(1), 1, 2, 2 }),
				inside(func(f *event.Facts) { f.StartedAt, f.EndedAt, f.Prompts = new(int64(1)), new(int64(2)), new(99) }),
			}, testPeriod)

			assert.Equal(t, Summary{
				Period: testPeriod, Sessions: 2, ByClient: map[event.Client]int{event.Claude: 2}, Prompts: new(4), ToolCalls: 10,
				Interrupts: 1, Compactions: 2, ToolFailures: new(2), ToolFailureRate: new(0.2), Branches: []string{},
			}, got)
		})

		t.Run("クライアントごとに数える", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(*event.Facts) {}), inside(func(f *event.Facts) { f.Client = event.Codex }),
			}, testPeriod)

			assert.Equal(t, map[event.Client]int{event.Claude: 1, event.Codex: 1}, got.ByClient)
		})

		t.Run("ブランチを重複なく名前順に並べる", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(f *event.Facts) { f.Branches = []string{"b", "a"} }), inside(func(f *event.Facts) { f.Branches = []string{"a"} }),
			}, testPeriod)

			assert.Equal(t, []string{"a", "b"}, got.Branches)
		})

		t.Run("スキルの呼び出しを合算する", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(f *event.Facts) { f.SkillCalls = event.SkillCalls{{Name: "commit", Count: 2}} }),
				inside(func(f *event.Facts) { f.SkillCalls = event.SkillCalls{{Name: "commit", Count: 1}} }),
			}, testPeriod)

			assert.Equal(t, event.SkillCalls{{Name: "commit", Count: 3}}, got.SkillCalls)
		})

		t.Run("発話を観測できないセッションがあれば、発話の合計は出さない", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(f *event.Facts) { f.Prompts = new(7) }),
				inside(func(f *event.Facts) { f.Client, f.Prompts, f.ToolCalls = event.Codex, nil, 5 }),
			}, testPeriod)

			assert.Nil(t, got.Prompts)
			assert.Equal(t, 5, got.ToolCalls)
		})

		t.Run("失敗もスキルも観測できなければ、nilのままにする", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{inside(func(f *event.Facts) { f.ToolCalls = 5 })}, testPeriod)

			assert.Nil(t, got.ToolFailures)
			assert.Nil(t, got.ToolFailureRate)
			assert.Nil(t, got.SkillCalls)
		})

		t.Run("観測して0件なら0として残し、呼び出しが0なら失敗率は出さない", func(t *testing.T) {
			t.Parallel()

			got := Summarize([]event.Facts{
				inside(func(f *event.Facts) { f.SkillCalls, f.ToolFailures = event.SkillCalls{}, new(0) }),
			}, testPeriod)

			assert.Equal(t, event.SkillCalls{}, got.SkillCalls)
			assert.Equal(t, new(0), got.ToolFailures)
			assert.Nil(t, got.ToolFailureRate)
		})

		t.Run("該当するセッションが無くても、空の結果を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, Summary{
				Period: testPeriod, ByClient: map[event.Client]int{}, Prompts: new(0), Branches: []string{},
			}, Summarize(nil, testPeriod))
		})
	})
}

func Test_merge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のセッションの値を変えずに足す", func(t *testing.T) {
			t.Parallel()

			first := event.SkillCalls{{Name: "commit", Count: 2}}

			total := merge(merge(nil, first), event.SkillCalls{{Name: "commit", Count: 1}, {Name: "submit-pr", Count: 4}})

			assert.Equal(t, event.SkillCalls{{Name: "commit", Count: 3}, {Name: "submit-pr", Count: 4}}, total)
			assert.Equal(t, event.SkillCalls{{Name: "commit", Count: 2}}, first)
		})

		t.Run("観測できないものは足さない", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, merge(nil, nil))
		})

		t.Run("観測して0件なら、nilでない空にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.SkillCalls{}, merge(nil, event.SkillCalls{}))
		})
	})
}

func Test_parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない行を飛ばし、書かれた順に渡す", func(t *testing.T) {
			t.Parallel()

			got := slices.Collect(parse(event.Claude, strings.Join([]string{claudePrompt(t, 300, "s1"), "壊れた行", claudePrompt(t, 100, "s1")}, "\n")))

			require.Len(t, got, 2)
			assert.Equal(t, int64(300), got[0].At)
			assert.Equal(t, int64(100), got[1].At)
		})

		t.Run("受け取る側が止めれば、続きを渡さない", func(t *testing.T) {
			t.Parallel()

			next, stop := iter.Pull(parse(event.Claude, claudePrompt(t, 300, "s1")+"\n"+claudePrompt(t, 100, "s1")))

			first, ok := next()
			require.True(t, ok)
			assert.Equal(t, int64(300), first.At)

			stop()

			_, ok = next()
			assert.False(t, ok)
		})
	})
}

func TestFold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間に入るイベントだけを畳み、読めない行は飛ばす", func(t *testing.T) {
			t.Parallel()

			content := strings.Join([]string{"壊れた行", claudePrompt(t, 150, "s1"), claudePrompt(t, 900, "s1")}, "\n")

			got := Fold([]string{content}, testPeriod, event.Claude, nil)

			assert.Len(t, got.Events, 1)
			assert.Equal(t, new(1), got.Facts.Prompts)
		})

		t.Run("複数のファイルを1つの窓として畳み、セッションを重複なく数える", func(t *testing.T) {
			t.Parallel()

			contents := []string{claudePrompt(t, 150, "s1") + "\n" + claudePrompt(t, 160, "s1"), claudePrompt(t, 170, "s2")}

			got := Fold(contents, testPeriod, event.Claude, nil)

			assert.Len(t, got.Events, 3)
			assert.Equal(t, 2, got.Sessions)
		})

		t.Run("belongsを満たさないイベントを除く", func(t *testing.T) {
			t.Parallel()

			contents := []string{claudePrompt(t, 150, "s1") + "\n" + claudePrompt(t, 160, "s2")}

			got := Fold(contents, testPeriod, event.Claude, func(e event.Event) bool { return *e.SessionID == "s2" })

			assert.Len(t, got.Events, 1)
			assert.Equal(t, new("s2"), got.Facts.SessionID)
		})

		t.Run("Codexは、識別子の無いイベントも1ファイルを1セッションと数える", func(t *testing.T) {
			t.Parallel()

			contents := []string{
				strings.Join([]string{
					codexRow(t, 150, "event_msg", object{"type": "user_message"}),
					codexRow(t, 151, "event_msg", object{"type": "user_message"}),
					codexRow(t, 160, "response_item", object{"type": "function_call_output", "output": "Script failed"}),
					codexRow(t, 900, "event_msg", object{"type": "user_message"}),
				}, "\n"),
				claudePrompt(t, 155, "s1"),
			}

			got := Fold(contents, testPeriod, event.Codex, nil)

			assert.Equal(t, 1, got.Sessions)
			assert.Equal(t, new(2), got.Facts.Prompts)
			assert.Equal(t, new(1), got.Facts.ToolFailures)
			assert.Nil(t, got.Facts.SkillCalls)
		})

		t.Run("Codexのユーザー役の項目だけでは、発話の数を確定しない", func(t *testing.T) {
			t.Parallel()

			content := codexRow(t, 150, "response_item", object{
				"type": "message", "role": "user", "content": []any{object{"type": "input_text", "text": "環境情報"}},
			}) + "\n" + codexRow(t, 150, "response_item", object{"type": "function_call"})

			got := Fold([]string{content}, testPeriod, event.Codex, nil)

			assert.Nil(t, got.Facts.Prompts)
			assert.Equal(t, 1, got.Facts.ToolCalls)
		})

		t.Run("識別子の無いClaudeのイベントは、セッションに数えない", func(t *testing.T) {
			t.Parallel()

			content := rowAt(t, 150, object{"type": "user", "message": object{"content": "本文"}})

			got := Fold([]string{content}, testPeriod, event.Claude, nil)

			assert.Len(t, got.Events, 1)
			assert.Zero(t, got.Sessions)
		})

		t.Run("中身が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got := Fold(nil, testPeriod, event.Claude, nil)

			assert.Empty(t, got.Events)
			assert.Zero(t, got.Sessions)
		})
	})
}
