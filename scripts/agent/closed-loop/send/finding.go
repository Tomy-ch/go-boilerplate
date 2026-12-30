package send

import (
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
)

func actionable(sections map[string]string) bool {
	for _, heading := range []string{issue.Improvement, "Evidence"} {
		text := strings.TrimSpace(sections[heading])
		if text == "" || strings.HasPrefix(text, "該当なし") {
			return false
		}
	}

	return true
}

func recordedFinding(note string) map[string]string {
	first, body, found := strings.Cut(note, "\n")
	kind, classified := strings.CutPrefix(first, "kind: ")
	if !found || !classified || len(issue.KindsOf([]string{"feedback/" + kind})) != 1 {
		return nil
	}
	kept := map[string]string{"kind": kind}
	for name, content := range issue.ParseSections(body) {
		if public, reason := reading.Publishable(content); reason == reading.Accepted {
			kept[name] = public
		}
	}

	return kept
}
