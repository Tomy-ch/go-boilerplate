package send

import (
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/agent/closed-loop/transcript"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

var (
	skillNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
	skillFilePattern = regexp.MustCompile(`^\.claude/skills/([^/]+)/SKILL\.md$`)
)

// Observer は、窓を公開できる計測値にします。
type Observer struct {
	// Activity は、窓の期間の活動を返します。観測できなければ nil です。
	Activity func(w window.Window) *transcript.Activity
	// Skills は、名前を公開してよいスキルです。空なら、スキルの回数を載せません。
	Skills []string
}

// observed は、閉じた窓の計測値です。
type observed struct {
	window      window.Window
	closedAt    int64
	observation issue.Observation
	// events は、要約の材料です。観測できなければ nil です。
	events []event.Event
}

// DeclaredSkills は、HEAD に登録されたスキルの名前を返します。手元だけのスキルの名前を公開しないためです。
// 確かめられなければ空です。
func DeclaredSkills(git origin.Command) []string {
	out, err := git("ls-tree", "-rz", "--name-only", "HEAD", "--", ".claude/skills")
	if err != nil {
		return nil
	}

	var names []string

	for file := range strings.SplitSeq(out, "\x00") {
		if m := skillFilePattern.FindStringSubmatch(file); m != nil {
			names = append(names, m[1])
		}
	}

	return names
}

// observe は、閉じた worker の窓と、作業を観測できたその他の閉じた窓を計測します。
func (o Observer) observe(w window.Window) *observed {
	closedAt, ok := w.At(window.Closed)
	if !ok {
		return nil
	}

	observation := issue.Observation{
		WindowID: w.ID, Client: string(w.Client()), Branch: w.Branch, ClosedAt: new(closedAt),
	}
	if w.Worker {
		observation.Kind = "cluster-worker"
	}

	if openedAt, ok := w.At(window.Opened); ok {
		observation.OpenedAt = new(openedAt)
	}

	if w.Branch == "" {
		observation.BranchState = issue.Missing
		if w.BranchState == window.BranchAmbiguous {
			observation.BranchState = issue.Ambiguous
		}
	}

	for _, p := range w.Phases() {
		observation.Phases = append(observation.Phases, issue.Phase{From: p.From, To: p.To, Sec: int(p.DurationSec)})
	}

	activity := o.Activity(w)
	if activity == nil {
		if !w.Worker && !w.IsSubstantive(nil) {
			return nil
		}

		return &observed{window: w, closedAt: closedAt, observation: observation}
	}

	facts := activity.Facts
	if !w.Worker && !w.IsSubstantive(&facts) {
		return nil
	}

	observation.Sessions = &activity.Sessions
	observation.Prompts = facts.Prompts
	observation.ToolCalls = &facts.ToolCalls
	observation.ToolFailures = facts.ToolFailures
	observation.Interrupts = &facts.Interrupts
	observation.Skills = o.publicSkills(facts.SkillCalls)

	return &observed{window: w, closedAt: closedAt, observation: observation, events: activity.Events}
}

// publicSkills は、名前を公開してよいスキルだけを残します。
func (o Observer) publicSkills(calls event.SkillCalls) event.SkillCalls {
	if calls == nil || len(o.Skills) == 0 {
		return nil
	}

	public := event.SkillCalls{}

	for _, call := range calls {
		if skillNamePattern.MatchString(call.Name) && slices.Contains(o.Skills, call.Name) {
			public = append(public, call)
		}
	}

	return public
}
