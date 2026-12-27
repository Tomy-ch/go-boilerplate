package main

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	triggerIndent    = 2
	pullRequestEvent = "pull_request"
	titleFormat      = "pr={0} base={1} action={2}"
	runNameLine      = "run-name: ${{ github.event.pull_request && format('" + titleFormat + "', " +
		"github.event.pull_request.number, github.base_ref, github.event.action) || github.workflow }}"
)

var (
	commentRe        = regexp.MustCompile(`(^|\s)#.*$`)
	eventRe          = regexp.MustCompile(`^  ([a-z_]+):(\s|$)`)
	inlineTriggerRe  = regexp.MustCompile(`\bpull_request\b`)
	inlineEventsRe   = regexp.MustCompile(`^on:\s+(\w+|\[[\w, '"-]*\])$`)
	triggerKeyRe     = regexp.MustCompile(`^\s+['"]?([A-Za-z_-]+)['"]?\s*:`)
	plainRe          = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._/-]*$`)
	yamlWordRe       = regexp.MustCompile(`(?i)^(true|false|null|yes|no|on|off|y|n)$`)
	setupMiseRe      = regexp.MustCompile(`\./\.github/actions/setup-mise([^\w.-]|$)`)
	usesRe           = regexp.MustCompile(`\buses['"]?\s*:(.*)$`)
	usesValueRe      = regexp.MustCompile(`^\s+['"]?[\w./@:-]+['"]?$`)
	concurrencyKeyRe = regexp.MustCompile(`^  (group|cancel-in-progress):\s*(.+)$`)
	refRe            = regexp.MustCompile(`\$\{\{\s*(github\.ref|(github\.event_name == 'push' && '[^']*' \|\| )?` +
		`format\('[^'{}]*\{0\}[^'{}]*',\s*github\.ref\))\s*\}\}`)

	cancelsOnPullRequest = []string{"true", "${{ github.event_name == 'pull_request' }}"}
	miseFiles            = []string{"mise.toml", ".github/actions/setup-mise/action.yaml"}
)

type workflow struct {
	name  string
	path  string
	lines []string
}

type span struct {
	start int
	end   int
}

func (d *declarations) plan(workflows []workflow) ([]workflow, []error) {
	var changed []workflow
	var problems []error
	used := map[string]bool{}
	for _, w := range workflows {
		if w.name == gateFile {
			continue
		}
		trigger, found, err := w.trigger()
		if err != nil {
			problems = append(problems, err)
			used[w.name] = true
			continue
		}
		if !found {
			continue
		}
		used[w.name] = true
		check := d.checks[w.name]
		if check == nil {
			problems = append(problems, &detailError{errNotDeclared, w.name + "\n" + exampleCheck(w.name)})
			continue
		}
		problems = append(problems, w.inspect(check, trigger)...)
		if rewritten := w.rewrite(check, trigger); !slices.Equal(rewritten.lines, w.lines) {
			changed = append(changed, rewritten)
		}
	}
	for _, name := range d.names {
		if !used[name] {
			problems = append(problems, &detailError{errWorkflowGone, name + "（" + declarationFile + " から消してください）"})
		}
	}
	return changed, problems
}

func exampleCheck(name string) string {
	return declarationFile + " の checks へ次の形の検査を足してください:\n" +
		"{\"name\": \"" + strings.TrimSuffix(name, filepath.Ext(name)) + "\", \"workflow\": \"" + name + "\", " +
		"\"paths\": [\"" + workflowDir + "/" + name + "\"]}"
}

func (w workflow) trigger() (span, bool, error) {
	on, found := w.block("on")
	if !found {
		return span{}, false, &detailError{errTriggerForm, w.name + ": on: がありません"}
	}
	if head := stripComment(w.lines[on.start]); head != "on:" {
		if inlineTriggerRe.MatchString(head) || !inlineEventsRe.MatchString(head) {
			return span{}, false, &detailError{errTriggerForm, w.name + ": " + head}
		}
		return span{}, false, nil
	}
	var trigger span
	started, found := false, false
	for i := on.start + 1; i < on.end; i++ {
		line := stripComment(w.lines[i])
		if line == "" || started && strings.HasPrefix(line, strings.Repeat(" ", triggerIndent+1)) {
			continue
		}
		started = true
		event, readable := readEvent(line)
		if !readable {
			return span{}, false, &detailError{errTriggerForm, w.name + ": " + strings.TrimSpace(line)}
		}
		if event == pullRequestEvent {
			trigger, found = w.triggerBody(i+1, on.end), true
		}
	}
	return trigger, found, nil
}

func readEvent(line string) (string, bool) {
	event := eventRe.FindStringSubmatch(line)
	if event == nil {
		return "", false
	}
	return event[1], event[1] != pullRequestEvent || strings.HasSuffix(line, pullRequestEvent+":")
}

func (w workflow) block(key string) (span, bool) {
	start := slices.IndexFunc(w.lines, func(line string) bool { return strings.HasPrefix(line, key+":") })
	if start < 0 {
		return span{}, false
	}
	end := start + 1
	for end < len(w.lines) {
		line := stripComment(w.lines[end])
		if line != "" && !strings.HasPrefix(line, " ") {
			break
		}
		end++
	}
	return span{start: start, end: end}, true
}

func (w workflow) triggerBody(start, limit int) span {
	body := span{start: start, end: start}
	for i := start; i < limit; i++ {
		line := stripComment(w.lines[i])
		if line == "" {
			continue
		}
		if len(line)-len(strings.TrimLeft(line, " ")) <= triggerIndent {
			break
		}
		body.end = i + 1
	}
	return body
}

func stripComment(line string) string {
	return strings.TrimRight(commentRe.ReplaceAllString(line, ""), " \t")
}

func (w workflow) inspect(check *prCheck, trigger span) []error {
	var problems []error
	for _, line := range w.lines[trigger.start:trigger.end] {
		m := triggerKeyRe.FindStringSubmatch(stripComment(line))
		if m != nil && m[1] != "paths" && m[1] != "branches" {
			problems = append(problems, &detailError{errTriggerKey, w.name + ": " + m[1]})
		}
	}
	if check.paths != nil && !check.watched.matches(workflowDir+"/"+w.name) {
		problems = append(problems, &detailError{errSelfUnwatched, w.name})
	}
	if check.paths != nil && w.usesMise() && !slices.ContainsFunc(miseFiles, check.watched.matches) {
		problems = append(problems, &detailError{errMiseUnwatched, w.name})
	}
	if !w.cancelsStaleRuns() {
		problems = append(problems, &detailError{errConcurrency, w.name})
	}
	return problems
}

func (w workflow) usesMise() bool {
	on, _ := w.block("on")
	outside := slices.Concat(w.lines[:on.start], w.lines[on.end:])
	return slices.ContainsFunc(outside, func(line string) bool {
		line = stripComment(line)
		uses := usesRe.FindStringSubmatch(line)
		return setupMiseRe.MatchString(line) || uses != nil && !usesValueRe.MatchString(uses[1])
	})
}

func (w workflow) cancelsStaleRuns() bool {
	block, found := w.block("concurrency")
	if !found {
		return false
	}
	perRef, cancels := false, false
	for _, line := range w.lines[block.start:block.end] {
		m := concurrencyKeyRe.FindStringSubmatch(stripComment(line))
		if m == nil {
			continue
		}
		if m[1] == "group" {
			perRef = refRe.MatchString(m[2])
		} else {
			cancels = slices.Contains(cancelsOnPullRequest, m[2])
		}
	}
	return perRef && cancels
}

func (w workflow) rewrite(check *prCheck, trigger span) workflow {
	w.lines = slices.Concat(w.lines[:trigger.start], check.render(), w.lines[trigger.end:])
	return w.titled()
}

func (w workflow) titled() workflow {
	lines := slices.Clone(w.lines)
	if block, found := w.block("run-name"); found {
		end := block.start + 1
		for end < block.end && strings.HasPrefix(lines[end], " ") {
			end++
		}
		lines = slices.Delete(lines, block.start, end)
	}
	name := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "name:") })
	w.lines = slices.Insert(lines, name+1, runNameLine)
	return w
}

func (c *prCheck) render() []string {
	var lines []string
	if c.branches != nil {
		lines = append(lines, "    branches:")
		for _, branch := range c.branches {
			if !plainRe.MatchString(branch) || yamlWordRe.MatchString(branch) {
				branch = quote(branch)
			}
			lines = append(lines, "      - "+branch)
		}
	}
	if c.paths != nil {
		lines = append(lines, "    paths:")
		for _, path := range c.paths {
			lines = append(lines, "      - "+quote(path))
		}
	}
	return lines
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
