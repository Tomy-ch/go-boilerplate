package reading

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_prompt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測と、選んだ理由の付いた抜粋を順に並べる", func(t *testing.T) {
			t.Parallel()

			got := prompt(issue.Observation{WindowID: "w1", Client: "claude"}, []candidate{
				{reason: reasonCorrective, text: "そうじゃなくて"}, {reason: reasonConversation, text: "進めて"},
			})

			assert.Contains(t, got, "## 観測（決定論的に数えた値）\n\n窓 ID: w1\nクライアント: claude\n\n"+
				"## 読解候補（機械が選んだ逐語の抜粋）\n\n- `corrective`\n  > そうじゃなくて\n- `conversation`\n  > 進めて\n\n## 出力\n")
		})

		t.Run("埋める節を本文と同じ順に挙げ、推測と引用を禁じる", func(t *testing.T) {
			t.Parallel()

			got := prompt(issue.Observation{}, nil)

			assert.Contains(t, got, "## "+strings.Join(issue.SectionNames, "\n## ")+"\n\n書き方:\n")
			assert.Contains(t, got, "読み取れないことは書かない")
			assert.Contains(t, got, "引用を含む節は破棄される")
		})

		t.Run("使える分類を最後の行で挙げる", func(t *testing.T) {
			t.Parallel()

			got := prompt(issue.Observation{}, nil)

			assert.Equal(t, "  kinds: skill / architecture / documentation / tooling / ai-misread / ci / developer-experience のうち該当するもの",
				got[strings.LastIndex(got, "\n")+1:])
		})
	})
}

func Test_observed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測できた項目をすべて並べる", func(t *testing.T) {
			t.Parallel()

			got := observed(issue.Observation{
				WindowID: "w1", Client: "claude", Branch: "feature/x", Prompts: new(12), ToolCalls: new(40), ToolFailures: new(0), Interrupts: new(1),
				Skills: event.SkillCalls{{Name: "commit", Count: 2}, {Name: "submit-pr", Count: 1}},
				Phases: []issue.Phase{{From: "openedAt", To: "implStartedAt", Sec: 300}},
			})

			assert.Equal(t, []string{
				"窓 ID: w1", "クライアント: claude", "ブランチ: feature/x", "人の発話: 12", "ツール呼び出し: 40", "ツール失敗: 0", "中断: 1",
				"スキル呼び出し: commit 2, submit-pr 1", "フェーズ openedAt → implStartedAt: 300 秒",
			}, got)
		})

		t.Run("観測できなかった項目は書かない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"窓 ID: w1", "クライアント: codex"}, observed(issue.Observation{WindowID: "w1", Client: "codex"}))
		})
	})
}

func Test_parseAnswer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("節と、最後の行の分類に分ける", func(t *testing.T) {
			t.Parallel()

			sections, kinds := parseAnswer("## Outcome\n1 行目\n2 行目\n\n## Friction\n遅かった\nkinds: skill, ci\n\u3000\n")

			assert.Equal(t, map[string]string{"Outcome": "1 行目\n2 行目", "Friction": "遅かった"}, sections)
			assert.Equal(t, []issue.Kind{issue.KindSkill, issue.KindCI}, kinds)
		})

		t.Run("分類の名前だけの最後の行も、分類として読む", func(t *testing.T) {
			t.Parallel()

			sections, kinds := parseAnswer("## Outcome\n終わった\n\nskill, documentation")

			assert.Equal(t, map[string]string{"Outcome": "終わった"}, sections)
			assert.Equal(t, []issue.Kind{issue.KindSkill, "documentation"}, kinds)
		})

		t.Run("途中のkindsの行は、本文に残す", func(t *testing.T) {
			t.Parallel()

			sections, kinds := parseAnswer("## Evidence\nkinds: ラベル設計の話をした\n## Outcome\nok\n")

			assert.Equal(t, map[string]string{"Evidence": "kinds: ラベル設計の話をした", "Outcome": "ok"}, sections)
			assert.Equal(t, []issue.Kind{}, kinds)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない見出しの節を捨てる", func(t *testing.T) {
			t.Parallel()

			sections, _ := parseAnswer("## Outcome\nok\n## Nonsense\n拾わない\n")
			assert.Equal(t, map[string]string{"Outcome": "ok"}, sections)
		})

		t.Run("秘密情報らしき形を含む節だけを捨てる", func(t *testing.T) {
			t.Parallel()

			sections, _ := parseAnswer("## Outcome\nok\n## Evidence\nDB_PASS=hunter2secret を貼っていた")
			assert.Equal(t, map[string]string{"Outcome": "ok"}, sections)
		})

		t.Run("空の答えからは、節も分類も得られない", func(t *testing.T) {
			t.Parallel()

			sections, kinds := parseAnswer("")

			assert.Empty(t, sections)
			assert.Empty(t, kinds)
		})
	})
}

func Test_parseKinds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない分類と重なりを除いて読む", func(t *testing.T) {
			t.Parallel()

			got, ok := parseKinds("kinds: skill, 未知, ci , skill")

			require.True(t, ok)
			assert.Equal(t, []issue.Kind{issue.KindSkill, issue.KindCI}, got)
		})

		t.Run("空なら、当てはまる分類が無いと読む", func(t *testing.T) {
			t.Parallel()

			got, ok := parseKinds("kinds:")

			require.True(t, ok)
			assert.Equal(t, []issue.Kind{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("kindsを省いた行に分類でない語があれば、分類の行としない", func(t *testing.T) {
			t.Parallel()

			_, ok := parseKinds("skill, その他")
			assert.False(t, ok)
		})
	})
}
