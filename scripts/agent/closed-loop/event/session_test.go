package event

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkillCalls_Add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ名前は合算し、観測した順を保つ", func(t *testing.T) {
			t.Parallel()

			calls := SkillCalls{}.Add("submit-pr", 1).Add("commit", 1).Add("submit-pr", 2)

			assert.Equal(t, SkillCalls{{Name: "submit-pr", Count: 3}, {Name: "commit", Count: 1}}, calls)
		})
	})
}

func TestSkillCalls_MarshalJSON(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測した順のオブジェクトにし、名前を符号化する", func(t *testing.T) {
			t.Parallel()

			got, err := SkillCalls{{Name: `z"`, Count: 2}, {Name: "a", Count: 1}}.MarshalJSON()

			require.NoError(t, err)
			assert.Equal(t, `{"z\"":2,"a":1}`, string(got))
		})

		t.Run("1件も無ければ空のオブジェクトにする", func(t *testing.T) {
			t.Parallel()

			got, err := SkillCalls{}.MarshalJSON()

			require.NoError(t, err)
			assert.Equal(t, []byte("{}"), got)
		})
	})
}

func TestSummarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種別ごとに数える", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{{Kind: KindPrompt}, {Kind: KindToolCall}, {Kind: KindInterrupt}, {Kind: KindCompact}})

			assert.Equal(t, new(1), facts.Prompts)
			assert.Equal(t, 1, facts.ToolCalls)
			assert.Equal(t, 1, facts.Interrupts)
			assert.Equal(t, 1, facts.Compactions)
		})

		t.Run("人が打っていない文を発話に数えない", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{
				prompted("やって", nil),
				prompted("<task-notification>完了</task-notification>", new(true)),
				prompted("<command-name>/clear</command-name>", nil),
				prompted("付随の文", new(false)),
			})

			assert.Equal(t, new(1), facts.Prompts)
		})

		t.Run("Codexの発話の記録がすべて人のものでなければ、未観測ではなく0にする", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Codex, []Event{prompted("<system-reminder>注入</system-reminder>", nil)})

			assert.Equal(t, new(0), facts.Prompts)
		})

		t.Run("スキルの呼び出しをツールの呼び出しにも数え、同じスキルを合算する", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{
				{Kind: KindSkillInvoke, Skill: new("commit")},
				{Kind: KindSkillInvoke, Skill: new("commit")},
				{Kind: KindSkillInvoke, Skill: new("submit-pr")},
			})

			assert.Equal(t, 3, facts.ToolCalls)
			assert.Equal(t, SkillCalls{{Name: "commit", Count: 2}, {Name: "submit-pr", Count: 1}}, facts.SkillCalls)
		})

		t.Run("名前の無いスキルの呼び出しは、ツールの呼び出しにだけ数える", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{{Kind: KindSkillInvoke}})

			assert.Equal(t, 1, facts.ToolCalls)
			assert.Equal(t, SkillCalls{}, facts.SkillCalls)
		})

		t.Run("ブランチを重複なく名前順に並べる", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{{Branch: new("b")}, {Branch: new("a")}, {Branch: new("b")}})

			assert.Equal(t, []string{"a", "b"}, facts.Branches)
		})

		t.Run("失敗した結果を数える", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{{Kind: KindToolResult, OK: new(false)}, {Kind: KindToolResult, OK: new(true)}})

			assert.Equal(t, new(1), facts.ToolFailures)
		})

		t.Run("成否を観測できて失敗が無ければ0を返す", func(t *testing.T) {
			t.Parallel()

			facts := Summarize(Claude, []Event{{Kind: KindToolResult, OK: new(true)}})

			assert.Equal(t, new(0), facts.ToolFailures)
		})

		t.Run("Codexではスキルの呼び出しを観測できないのでnilになる", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, Summarize(Codex, []Event{{Kind: KindToolCall}}).SkillCalls)
		})

		t.Run("Codexに発話の記録が無ければ、発話の数はnilになる", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, Summarize(Codex, []Event{{Kind: KindToolCall}}).Prompts)
		})

		t.Run("成否を1件も観測できなければ、失敗の数はnilになる", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, Summarize(Codex, []Event{{Kind: KindToolResult}}).ToolFailures)
		})

		t.Run("イベントが無くても、Claudeの発話は0とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Facts{Client: Claude, Branches: []string{}, Prompts: new(0), SkillCalls: SkillCalls{}}, Summarize(Claude, nil))
		})
	})
}

func TestFacts_invoke(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の有る起動は、呼び出しとスキルごとの回数の両方に数える", func(t *testing.T) {
			t.Parallel()

			var facts Facts

			facts.invoke(new("commit"))

			assert.Equal(t, Facts{ToolCalls: 1, SkillCalls: SkillCalls{{Name: "commit", Count: 1}}}, facts)
		})

		t.Run("名前の無い起動だけなら、スキルの集計はnilのままにする", func(t *testing.T) {
			t.Parallel()

			var facts Facts

			facts.invoke(nil)

			assert.Equal(t, Facts{ToolCalls: 1}, facts)
		})

		t.Run("名前の無い起動は、呼び出しとしてだけ数える", func(t *testing.T) {
			t.Parallel()

			facts := Facts{ToolCalls: 1, SkillCalls: SkillCalls{{Name: "commit", Count: 1}}}

			facts.invoke(nil)

			assert.Equal(t, Facts{ToolCalls: 2, SkillCalls: SkillCalls{{Name: "commit", Count: 1}}}, facts)
		})
	})
}

func TestFacts_observe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初に見つかったセッションと、最小と最大の時刻と、重複の無いブランチを持つ", func(t *testing.T) {
			t.Parallel()

			var facts Facts

			facts.observe(Event{At: 300, Branch: new("b")})
			facts.observe(Event{At: 100, SessionID: new("s1"), Branch: new("a")})
			facts.observe(Event{At: 200, SessionID: new("s2"), Branch: new("b")})

			assert.Equal(t, Facts{
				SessionID: new("s1"), StartedAt: new(int64(100)), EndedAt: new(int64(300)), Branches: []string{"b", "a"},
			}, facts)
		})

		t.Run("セッションを持つイベントが無ければnilのままにする", func(t *testing.T) {
			t.Parallel()

			var facts Facts

			facts.observe(Event{At: 100})

			assert.Nil(t, facts.SessionID)
		})
	})
}
