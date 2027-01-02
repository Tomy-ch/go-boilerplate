package send

import (
	"context"
	"fmt"
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
)

func workerFinding(note string) map[string]string {
	kind, body, ok := strings.Cut(note, "\n")
	name, named := strings.CutPrefix(kind, "kind: ")
	if !ok || !named || len(issue.KindsOf([]string{"feedback/" + name})) != 1 {
		return nil
	}

	sections := issue.ParseSections(body)
	finding := map[string]string{"kind": name}
	for _, heading := range []string{"Friction", "Evidence", issue.Improvement} {
		text, refusal := reading.Publishable(sections[heading])
		if refusal != reading.Accepted || strings.HasPrefix(strings.TrimSpace(text), "該当なし") {
			return nil
		}
		finding[heading] = text
	}

	return finding
}

func (d *delivery) sendWorker(ctx context.Context, target observed, attempted bool) (outcome, error) {
	observation := target.observation
	id := observation.WindowID
	observation.Branch, observation.BranchState = "", ""
	observation.SummaryState = issue.SummaryDisabled
	if d.malformed(id, observation) {
		return pending, nil
	}

	if d.workerSeen == nil {
		number, seen, err := issue.WorkerSink(func(args ...string) (string, error) {
			return d.GitHub(append([]string{"api", "--hostname", d.repository.host, "--paginate"}, args...)...)
		}, d.repository.slug)
		if err != nil || number == 0 {
			return d.hold(id, "worker 観測の専用 Issue を確認できません。"), ctx.Err()
		}
		d.workerSink, d.workerSeen = number, seen
	}

	if _, found := d.workerSeen[id]; !found {
		if attempted && !d.retry {
			return d.hold(id, "前回のコメントの未作成を確認し、--retry-unconfirmed で対象窓を指定してください。"), nil
		}
		if err := ctx.Err(); err != nil {
			return pending, err
		}
		if err := d.state.saveAttempt(attempt{WindowID: id, Repository: d.repository.url}); err != nil {
			return pending, err
		}

		path := fmt.Sprintf("repos/%s/issues/%d/comments", d.repository.slug, d.workerSink)
		association, err := d.Create("api", "--hostname", d.repository.host, "--method", "POST",
			"--jq", ".author_association", "-f", "body="+issue.WorkerCommentPrefix+observation.Block(), path)
		switch strings.TrimSpace(association) {
		case "OWNER", "MEMBER", "COLLABORATOR":
		default:
			return d.hold(id, "worker 観測コメントを確認できません。"), ctx.Err()
		}
		if err != nil {
			return d.hold(id, "worker 観測コメントを確認できません。"), ctx.Err()
		}
		d.workerSeen[id] = observation
		attempted = true
	}

	d.store = d.store.with(entry{WindowID: id, WorkerObservation: true, UpdatedAt: d.Now.Unix()})
	if err := d.state.saveIndex(d.store); err != nil {
		return pending, err
	}
	if attempted {
		return sent, d.state.removeAttempt(id)
	}

	return sent, nil
}
