package send

import (
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/transcript"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
)

func TestDeclaredSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HEADに登録されたスキルの名前だけを返す", func(t *testing.T) {
			t.Parallel()

			var asked []string

			got := DeclaredSkills(func(args ...string) (string, error) {
				asked = args

				return ".claude/skills/a/SKILL.md\x00.claude/skills/a/notes/SKILL.md\x00.claude/skills/README.md\x00.claude/skills/b-1/SKILL.md\x00", nil
			})

			assert.Equal(t, []string{"a", "b-1"}, got)
			assert.Equal(t, []string{"ls-tree", "-rz", "--name-only", "HEAD", "--", ".claude/skills"}, asked)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確かめられなければ、1つも公開してよいとしない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, DeclaredSkills(answering(t, nil)))
		})
	})
}

func TestObserver_observe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("打刻と活動を計測値にし、要約の材料を添える", func(t *testing.T) {
			t.Parallel()

			events := []event.Event{{Kind: event.KindPrompt, At: 150}}
			observer := Observer{Skills: []string{"known"}, Activity: activity(&transcript.Activity{
				Sessions: 2, Events: events, Facts: event.Facts{
					Prompts:      new(3),
					ToolCalls:    4,
					ToolFailures: new(1),
					Interrupts:   5,
					SkillCalls:   event.SkillCalls{{Name: "known", Count: 2}, {Name: "local", Count: 1}},
				},
			})}

			got := observer.observe(worked())

			assert.Equal(t, &observed{window: worked(), closedAt: 200, events: events, observation: issue.Observation{
				WindowID:     "w1",
				Client:       "claude",
				Branch:       "feature/a",
				OpenedAt:     new(int64(100)),
				ClosedAt:     new(int64(200)),
				Phases:       []issue.Phase{{From: window.Opened, To: "implStartedAt", Sec: 50}, {From: "implStartedAt", To: window.Closed, Sec: 50}},
				Sessions:     new(2),
				Prompts:      new(3),
				ToolCalls:    new(4),
				ToolFailures: new(1),
				Interrupts:   new(5),
				Skills:       event.SkillCalls{{Name: "known", Count: 2}},
			}}, got)
		})

		t.Run("ブランチを決められなかった理由を載せる", func(t *testing.T) {
			t.Parallel()

			missing, ambiguous := worked(), worked()
			missing.Branch = ""
			ambiguous.Branch, ambiguous.BranchState = "", window.BranchAmbiguous

			assert.Equal(t, issue.Missing, Observer{Activity: activity(nil)}.observe(missing).observation.BranchState)
			assert.Equal(t, issue.Ambiguous, Observer{Activity: activity(nil)}.observe(ambiguous).observation.BranchState)
		})

		t.Run("活動を読めなくても、作業の打刻があれば打刻だけを計測値にする", func(t *testing.T) {
			t.Parallel()

			got := Observer{Activity: activity(nil)}.observe(worked())

			assert.Nil(t, got.events)
			assert.Nil(t, got.observation.Sessions)
			assert.Nil(t, got.observation.ToolCalls)
			assert.Equal(t, new(int64(200)), got.observation.ClosedAt)
		})

		t.Run("人が止めただけの窓も計測する", func(t *testing.T) {
			t.Parallel()

			w := worked()
			delete(w.Marks, "implStartedAt")

			got := Observer{Activity: activity(&transcript.Activity{Sessions: 1, Facts: event.Facts{Interrupts: 1}})}.observe(w)

			assert.Equal(t, new(1), got.observation.Interrupts)
			assert.Equal(t, new(0), got.observation.ToolCalls)
		})

		t.Run("閉じていない窓は計測しない", func(t *testing.T) {
			t.Parallel()

			w := worked()
			delete(w.Marks, window.Closed)

			assert.Nil(t, Observer{Activity: activity(nil)}.observe(w))
		})

		t.Run("作業の打刻も活動も無い窓は計測しない", func(t *testing.T) {
			t.Parallel()

			w := worked()
			delete(w.Marks, "implStartedAt")

			assert.Nil(t, Observer{Activity: activity(nil)}.observe(w))
			assert.Nil(t, Observer{Activity: activity(&transcript.Activity{Sessions: 1, Facts: event.Facts{Prompts: new(0)}})}.observe(w))
		})
	})
}

func TestObserver_publicSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録済みで、公開できる形の名前だけを残す", func(t *testing.T) {
			t.Parallel()

			got := Observer{Skills: []string{"known", "text: invalid"}}.publicSkills(event.SkillCalls{
				{Name: "known", Count: 2}, {Name: "unknown", Count: 3}, {Name: "text: invalid", Count: 7},
			})
			assert.Equal(t, event.SkillCalls{{Name: "known", Count: 2}}, got)
		})

		t.Run("1つも残らなければ、観測して0件だったとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.SkillCalls{}, Observer{Skills: []string{"known"}}.publicSkills(event.SkillCalls{{Name: "local", Count: 1}}))
		})

		t.Run("回数か登録された名前が無ければ、観測できなかったとする", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, Observer{Skills: []string{"known"}}.publicSkills(nil))
			assert.Nil(t, Observer{}.publicSkills(event.SkillCalls{{Name: "known", Count: 2}}))
		})
	})
}

// activity は、どの窓にも a を返します。
func activity(a *transcript.Activity) func(window.Window) *transcript.Activity {
	return func(window.Window) *transcript.Activity { return a }
}
