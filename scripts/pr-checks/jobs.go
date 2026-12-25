package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	localCallPrefix = "./" + workflowDir + "/"
	exprOpen        = "${{"
	exprClose       = "}}"
)

var (
	jobNameRe       = regexp.MustCompile(`^ {2}([A-Za-z_][\w-]*):$`)
	jobKeyRe        = regexp.MustCompile(`^ {4}([a-z-]+):(?: +(.+))?$`)
	jobValueRe      = regexp.MustCompile(`^ {4}(?: +|- )\S`)
	jobRefRe        = regexp.MustCompile(`^[A-Za-z_][\w-]*$`)
	onPullRequestRe = regexp.MustCompile(`^github\.event_name\s*==\s*'pull_request'$`)
	otherEventRe    = regexp.MustCompile(`^github\.event_name\s*(?:==\s*'[a-z_]+'|!=\s*'pull_request')$`)
)

type job struct {
	name      string
	condition string
	needs     []string
	calls     string
	tolerates bool
}

type jobFields map[string][]string

type jobSkip struct {
	cause     string
	elsewhere bool
}

type jobGraph struct {
	jobs  map[string]job
	skips map[string]jobSkip
}

type workflowSet map[string]workflow

func (d *declarations) inspectJobs(workflows []workflow) []error {
	set := workflowSet{}
	for _, w := range workflows {
		set[w.name] = w
	}
	var problems []error
	for _, name := range d.names {
		if w, found := set[name]; found {
			problems = append(problems, set.inspect(w, d.checks[name].skips, nil)...)
		}
	}
	return problems
}

func (s workflowSet) inspect(w workflow, skips map[string]string, callers []string) []error {
	jobs, err := w.jobs()
	if err != nil {
		return []error{err}
	}
	graph := newJobGraph(jobs)
	callers = append(slices.Clone(callers), w.name)
	var problems []error
	for _, j := range jobs {
		if j.tolerates {
			problems = append(problems, &detailError{errJobTolerant, w.name + ": " + j.name + "（continue-on-error を外してください）"})
		}
		skipped := s.skipProblems(w, j, graph.skip(j.name), callers)
		_, excused := skips[j.name]
		switch {
		case !excused:
			problems = append(problems, skipped...)
		case len(skipped) == 0:
			problems = append(problems, unusedSkip(w, j.name, "飛ばされない job です"))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(skips)) {
		if _, found := graph.jobs[name]; !found {
			problems = append(problems, unusedSkip(w, name, "この名前の job はありません"))
		}
	}
	return problems
}

func (s workflowSet) skipProblems(w workflow, j job, v jobSkip, callers []string) []error {
	switch {
	case v.elsewhere:
		return nil
	case v.cause != "":
		return []error{skippedJob(w, j, v.cause)}
	case j.calls == "":
		return nil
	}
	name, local := strings.CutPrefix(j.calls, localCallPrefix)
	called, found := s[name]
	switch {
	case !local:
		return []error{skippedJob(w, j, "読めない workflow を呼び出しています: "+j.calls)}
	case !found || slices.Contains(callers, name):
		return []error{&detailError{errJobForm, w.name + ": " + j.name + ": uses: " + j.calls}}
	}
	return s.inspect(called, nil, callers)
}

func skippedJob(w workflow, j job, cause string) error {
	return &detailError{errJobSkipped, w.name + ": " + j.name + ": " + cause +
		"（必ず走るように直すか、" + declarationFile + " のこの検査の skippableJobs に理由を書いてください）"}
}

func unusedSkip(w workflow, name, cause string) error {
	return &detailError{errSkipUnused, w.name + ": " + name + ": " + cause +
		"（" + declarationFile + " の skippableJobs から消してください）"}
}

func newJobGraph(jobs []job) *jobGraph {
	graph := &jobGraph{jobs: map[string]job{}, skips: map[string]jobSkip{}}
	for _, j := range jobs {
		graph.jobs[j.name] = j
	}
	return graph
}

func (g *jobGraph) skip(name string) jobSkip {
	if v, judged := g.skips[name]; judged {
		return v
	}
	j, found := g.jobs[name]
	if !found {
		return jobSkip{cause: "この名前の job はありません"}
	}
	g.skips[name] = jobSkip{cause: "needs が循環しています"}
	v := classify(j.condition)
	v.elsewhere = v.elsewhere && len(j.needs) > 0
	for _, need := range j.needs {
		if v.cause == "" && g.skip(need).cause != "" {
			v.cause = "needs の " + need + " が pull request で走らないことがあります"
		}
	}
	g.skips[name] = v
	return v
}

func classify(condition string) jobSkip {
	expr := unwrap(condition)
	if expr == "" || onPullRequestRe.MatchString(expr) {
		return jobSkip{}
	}
	return jobSkip{cause: "if: " + condition, elsewhere: slices.ContainsFunc(conjuncts(expr), func(term string) bool {
		return otherEventRe.MatchString(term) && !onPullRequestRe.MatchString(term)
	})}
}

func unwrap(condition string) string {
	inner, opened := strings.CutPrefix(condition, exprOpen)
	inner, closed := strings.CutSuffix(inner, exprClose)
	if !opened || !closed {
		return condition
	}
	return strings.TrimSpace(inner)
}

// conjuncts は、式全体が真になるために必ず真でなければならない項を返す。確かに言えないときは nil を返す。
func conjuncts(expr string) []string {
	if strings.Contains(expr, exprOpen) {
		return nil
	}
	var terms []string
	depth, start, quoted := 0, 0, false
	for i := range len(expr) {
		switch {
		case expr[i] == '\'':
			quoted = !quoted
		case quoted:
		case expr[i] == '(':
			depth++
		case expr[i] == ')':
			depth--
		case depth > 0:
		case strings.HasPrefix(expr[i:], "||"):
			return nil
		case strings.HasPrefix(expr[i:], "&&"):
			terms = append(terms, strings.TrimSpace(expr[start:i]))
			start = i + len("&&")
		}
	}
	return append(terms, strings.TrimSpace(expr[start:]))
}

func (w workflow) jobs() ([]job, error) {
	names, fields, err := w.jobFields()
	if err != nil {
		return nil, err
	}
	jobs := make([]job, 0, len(names))
	for i, name := range names {
		j, err := fields[i].read(name)
		if err != nil {
			return nil, &detailError{err, w.name + ": " + name}
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func (w workflow) jobFields() ([]string, []jobFields, error) {
	block, found := w.block("jobs")
	if !found || stripComment(w.lines[block.start]) != "jobs:" {
		return nil, nil, &detailError{errJobForm, w.name + ": jobs: を読めません"}
	}
	var names []string
	var fields []jobFields
	key := ""
	for _, raw := range w.lines[block.start+1 : block.end] {
		line := stripComment(raw)
		if line == "" {
			continue
		}
		if m := jobNameRe.FindStringSubmatch(line); m != nil {
			names, fields, key = append(names, m[1]), append(fields, jobFields{}), ""
			continue
		}
		m := jobKeyRe.FindStringSubmatch(line)
		switch {
		case m != nil && len(fields) > 0:
			key = m[1]
			fields[len(fields)-1][key] = []string{m[2]}
		case key != "" && jobValueRe.MatchString(line):
			fields[len(fields)-1][key] = append(fields[len(fields)-1][key], strings.TrimSpace(line))
		default:
			return nil, nil, &detailError{errJobForm, w.name + ": " + strings.TrimSpace(line)}
		}
	}
	if len(names) == 0 {
		return nil, nil, &detailError{errJobForm, w.name + ": job がありません"}
	}
	return names, fields, nil
}

func (f jobFields) read(name string) (job, error) {
	condition, err := f.scalar("if")
	if err != nil {
		return job{}, err
	}
	calls, err := f.scalar("uses")
	if err != nil {
		return job{}, err
	}
	tolerates, err := f.scalar("continue-on-error")
	if err != nil {
		return job{}, err
	}
	needs, err := f.needs()
	if err != nil {
		return job{}, err
	}
	return job{
		name: name, condition: condition, needs: needs, calls: calls, tolerates: tolerates != "" && tolerates != "false",
	}, nil
}

func (f jobFields) scalar(key string) (string, error) {
	lines, found := f[key]
	if !found {
		return "", nil
	}
	if len(lines) != 1 || lines[0] == "" {
		return "", &detailError{errJobForm, key + " は 1 行で書いてください"}
	}
	return unquote(lines[0]), nil
}

func (f jobFields) needs() ([]string, error) {
	lines, found := f["needs"]
	if !found {
		return nil, nil
	}
	var needs []string
	list, opened := strings.CutPrefix(lines[0], "[")
	list, closed := strings.CutSuffix(list, "]")
	switch {
	case len(lines) == 1 && opened && closed:
		needs = strings.Split(list, ",")
	case len(lines) == 1:
		needs = lines
	case lines[0] == "":
		for _, line := range lines[1:] {
			needs = append(needs, strings.TrimPrefix(line, "- "))
		}
	}
	read := make([]string, 0, len(needs))
	for _, need := range needs {
		read = append(read, unquote(strings.TrimSpace(need)))
	}
	if len(read) == 0 || slices.ContainsFunc(read, func(need string) bool { return !jobRefRe.MatchString(need) }) {
		return nil, &detailError{errJobForm, "needs を読めません"}
	}
	return read, nil
}

func unquote(value string) string {
	if len(value) < len(`''`) || value[0] != value[len(value)-1] {
		return value
	}
	inner := value[1 : len(value)-1]
	switch {
	case value[0] == '\'':
		return strings.ReplaceAll(inner, "''", "'")
	case value[0] == '"' && !strings.Contains(inner, `\`):
		return inner
	}
	return value
}
