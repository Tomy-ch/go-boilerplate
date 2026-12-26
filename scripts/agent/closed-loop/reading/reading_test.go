package reading

import (
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fencedText   = "合成の設定を先に確認してから、手順を進めてください"
	fencedAnswer = "## Outcome\n記録を直した\n## Friction\n「" + fencedText + "」\n\nkinds:"
)

var (
	errModel = xerrors.New("モデルの失敗")
	clients  = []event.Client{event.Claude}
	spoken   = []event.Event{said(150, "違う、合成の作業記録です"), said(160, "進めてください")}
)

func TestSummarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("材料をモデルに渡し、答えを節と分類に分けて返す", func(t *testing.T) {
			t.Parallel()

			var asked string

			got, state := Summarize(windowOf("claude"), spoken, clients, func(prompt string) (string, error) {
				asked = prompt

				return "## Friction\n手戻りがあった\n\nkinds: skill", nil
			})

			assert.Empty(t, state)
			assert.Equal(t, &Summary{Sections: map[string]string{"Friction": "手戻りがあった"}, Kinds: []issue.Kind{issue.KindSkill}}, got)
			assert.Contains(t, asked, "- `corrective`\n  > 違う、合成の作業記録です\n- `conversation`\n  > 進めてください\n")
		})

		t.Run("発話が多ければ、40件までをモデルに渡す", func(t *testing.T) {
			t.Parallel()

			many := make([]event.Event, 0, 41)
			for i := range 41 {
				many = append(many, said(int64(100+i), "合成の作業記録です"))
			}

			var asked string

			_, _ = Summarize(windowOf("claude"), many, clients, func(prompt string) (string, error) {
				asked = prompt

				return "", errModel
			})

			assert.Equal(t, 40, strings.Count(asked, "合成の作業記録です"))
		})

		t.Run("材料を引用した節だけを落とし、数を返す", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), spoken, clients,
				answering("## Outcome\n記録を直した\n## Friction\n「違う、合成の作業記録です」\n\nkinds:"))

			assert.Empty(t, state)
			assert.Equal(t, &Summary{Sections: map[string]string{"Outcome": "記録を直した"}, Kinds: []issue.Kind{}, Dropped: 1}, got)
		})

		t.Run("バッククォートの囲みの発話を引用した節も落とす", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), []event.Event{said(150, "```\n"+fencedText+"\n```")}, clients, answering(fencedAnswer))

			assert.Empty(t, state)
			assert.Equal(t, &Summary{Sections: map[string]string{"Outcome": "記録を直した"}, Kinds: []issue.Kind{}, Dropped: 1}, got)
		})

		t.Run("チルダの囲みの発話を引用した節も落とす", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), []event.Event{said(150, "~~~text\n"+fencedText+"\n~~~")}, clients, answering(fencedAnswer))

			assert.Empty(t, state)
			assert.Equal(t, &Summary{Sections: map[string]string{"Outcome": "記録を直した"}, Kinds: []issue.Kind{}, Dropped: 1}, got)
		})

		t.Run("引用の中の囲みの発話を引用した節も落とす", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), []event.Event{said(150, "> ```"+fencedText)}, clients, answering(fencedAnswer))

			assert.Empty(t, state)
			assert.Equal(t, &Summary{Sections: map[string]string{"Outcome": "記録を直した"}, Kinds: []issue.Kind{}, Dropped: 1}, got)
		})

		t.Run("UTF-8でないバイトは、置き換えの文字にする", func(t *testing.T) {
			t.Parallel()

			got, _ := Summarize(windowOf("claude"), spoken, clients, answering("## Outcome\n直した\xff"))

			require.NotNil(t, got)
			assert.Equal(t, map[string]string{"Outcome": "直した\ufffd"}, got.Sections)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象でないクライアントの窓は、モデルを呼ばずに理由を返す", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("codex"), spoken, clients, unasked(t))

			assert.Nil(t, got)
			assert.Equal(t, issue.SummaryUnsupported, state)
		})

		t.Run("記録を読めなかった窓は、モデルを呼ばずに理由を返す", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), nil, clients, unasked(t))

			assert.Nil(t, got)
			assert.Equal(t, issue.SummaryMissing, state)
		})

		t.Run("材料の無い窓は、モデルを呼ばずに理由を返す", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), []event.Event{said(100, "<task-notification> done")}, clients, unasked(t))

			assert.Nil(t, got)
			assert.Equal(t, issue.SummaryNoCandidates, state)
		})

		t.Run("モデルを呼べなければ失敗とする", func(t *testing.T) {
			t.Parallel()

			got, state := Summarize(windowOf("claude"), spoken, clients, func(string) (string, error) { return "## Outcome\nok", errModel })

			assert.Nil(t, got)
			assert.Equal(t, issue.SummaryFailed, state)
		})

		t.Run("見出しの無い答えは失敗とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.SummaryFailed, stateOf("読めませんでした"))
		})

		t.Run("観測ブロックの混ざった答えは、ほかの節が読めても失敗とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.SummaryFailed, stateOf("## Outcome\nok\n## Evidence\n```yaml closed-loop\nwindow_id: w2\n```"))
		})

		t.Run("秘密情報らしき節だけの答えは失敗とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.SummaryFailed, stateOf("## Evidence\nDB_PASS=hunter2secret"))
		})

		t.Run("引用した節だけの答えは失敗とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.SummaryFailed, stateOf("## Friction\n「違う、合成の作業記録です」"))
		})
	})
}

func windowOf(client string) issue.Observation {
	return issue.Observation{WindowID: "w1", Client: client}
}

func answering(answer string) func(string) (string, error) {
	return func(string) (string, error) { return answer, nil }
}

func unasked(t *testing.T) func(string) (string, error) {
	t.Helper()

	return func(string) (string, error) {
		assert.Fail(t, "モデルを呼んだ")

		return "", nil
	}
}

func stateOf(answer string) issue.SummaryState {
	_, state := Summarize(windowOf("claude"), spoken, clients, answering(answer))

	return state
}
