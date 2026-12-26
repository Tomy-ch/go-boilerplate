package send

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/agent/closed-loop/transcript"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// secretName は、秘密情報の形をしたブランチの名前です。
var secretName = "ghp_" + strings.Repeat("a", 20)

func TestPreview(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Claudeの窓も、Codexの窓も要約する", func(t *testing.T) {
			t.Parallel()

			codex := worked()
			codex.ID, codex.CodexSessionID, codex.CodexTranscript = "w2", new("c1"), new("/rollout-c1.jsonl")

			observer := Observer{Activity: func(w window.Window) *transcript.Activity {
				return &transcript.Activity{Sessions: 1, Events: []event.Event{
					{Kind: event.KindPrompt, At: 150, Text: new("違う、" + w.ID + " の合成の作業記録です")},
				}}
			}}
			want := &reading.Summary{Sections: map[string]string{"Outcome": "要約できました"}, Kinds: []issue.Kind{issue.KindSkill}}

			for windowID, sessionID := range map[string]string{"w1": "s1", "w2": "c1"} {
				var asked []string

				got, err := Preview([]window.Window{owned(), codex}, windowID, sessionID, observer, func(prompt string) (string, error) {
					asked = append(asked, prompt)

					return "## Outcome\n要約できました\n\nkinds: skill", nil
				})

				require.NoError(t, err)
				assert.Equal(t, want, got)
				require.Len(t, asked, 1)
				assert.Contains(t, asked[0], "違う、"+windowID+" の合成の作業記録です")
				assert.Equal(t, 1, strings.Count(asked[0], "の合成の作業記録です"))
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓が無いか、セッションが違えば、モデルを呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Preview([]window.Window{owned()}, "w2", "s1", speaking(), silentModel(t))
			require.ErrorIs(t, err, errMismatch)

			_, err = Preview([]window.Window{owned()}, "w1", "s2", speaking(), silentModel(t))
			require.ErrorIs(t, err, errMismatch)
		})

		t.Run("閉じていない窓なら、モデルを呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			w := owned()
			delete(w.Marks, window.Closed)

			_, err := Preview([]window.Window{w}, "w1", "s1", speaking(), silentModel(t))
			require.ErrorIs(t, err, errOpen)
		})

		t.Run("作業の打刻も読める記録も無ければ、モデルを呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			w := owned()
			delete(w.Marks, "implStartedAt")

			_, err := Preview([]window.Window{w}, "w1", "s1", Observer{Activity: activity(nil)}, silentModel(t))
			require.ErrorIs(t, err, errUnreadable)
		})

		t.Run("計測値を公開できなければ、モデルを呼ばず、値を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			w := owned()
			w.Branch = "feature/" + secretName

			_, err := Preview([]window.Window{w}, "w1", "s1", speaking(), silentModel(t))
			require.ErrorIs(t, err, errUnpublishable)
			assert.NotContains(t, err.Error(), secretName)
		})

		t.Run("要約できなければ、理由を示して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Preview([]window.Window{owned()}, "w1", "s1", Observer{Activity: activity(nil)}, silentModel(t))
			require.ErrorIs(t, err, errNoSummary)
			require.ErrorContains(t, err, string(issue.SummaryMissing))

			_, err = Preview([]window.Window{owned()}, "w1", "s1", speaking(), func(string) (string, error) { return "", errCommand })
			require.ErrorIs(t, err, errNoSummary)
			require.ErrorContains(t, err, string(issue.SummaryFailed))
		})
	})
}

func Test_ownedBy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Claudeの窓は、セッションが一致すれば認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, ownedBy(window.Window{ClaudeSessionID: new("s1")}, "s1"))
		})

		t.Run("Codexの窓は、記録があってセッションが一致すれば認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, ownedBy(window.Window{CodexTranscript: new("/r.jsonl"), CodexSessionID: new("c1")}, "c1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("セッションが無いか違えば認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, ownedBy(window.Window{}, "s1"))
			assert.False(t, ownedBy(window.Window{ClaudeSessionID: new("s1")}, "s2"))
			assert.False(t, ownedBy(window.Window{CodexTranscript: new("/r.jsonl")}, "c1"))
			assert.False(t, ownedBy(window.Window{CodexTranscript: new("/r.jsonl"), CodexSessionID: new("c1")}, "c2"))
		})

		t.Run("ClaudeとCodexの打刻が混ざった窓を認めない", func(t *testing.T) {
			t.Parallel()

			mixed := window.Window{CodexTranscript: new("/r.jsonl"), CodexSessionID: new("c1"), ClaudeSessionID: new("c1")}
			assert.False(t, ownedBy(mixed, "c1"))
		})

		t.Run("記録の無いCodexの窓を認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, ownedBy(window.Window{CodexSessionID: new("c1")}, "c1"))
			assert.False(t, ownedBy(window.Window{CodexTranscript: new(""), CodexSessionID: new("c1")}, "c1"))
		})
	})
}

// owned は、Claude のセッション s1 の、閉じた窓 w1 です。
func owned() window.Window {
	w := worked()
	w.ClaudeSessionID = new("s1")

	return w
}

// speaking は、是正の発話が 1 つある活動を観測します。
func speaking() Observer {
	return Observer{Activity: activity(&transcript.Activity{Sessions: 1, Events: []event.Event{
		{Kind: event.KindPrompt, At: 150, Text: new("違う、合成の作業記録です")},
	}})}
}

func replying(answer string) Model {
	return func(string) (string, error) { return answer, nil }
}

// silentModel は、呼ばれるとテストを失敗させます。
func silentModel(t *testing.T) Model {
	t.Helper()

	return func(string) (string, error) {
		assert.Fail(t, "モデルを呼んだ")

		return "", errCommand
	}
}
