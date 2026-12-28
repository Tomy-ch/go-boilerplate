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

type skippableJob struct {
	job   string
	cause string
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
			problems = append(problems, set.inspect(w, d.checks[name].skippableJobs)...)
			problems = append(problems, set.inspectMise(w, d.checks[name])...)
		}
	}
	return problems
}

func (s workflowSet) inspect(w workflow, reasons map[string]string) []error {
	skippable, problems := s.examine(w, nil)
	readable := len(problems) == 0
	skipped := map[string]bool{}
	for _, found := range skippable {
		skipped[found.job] = true
		if _, excused := reasons[found.job]; !excused {
			problems = append(problems, &detailError{errJobSkipped, w.name + ": " + found.job + ": " + found.cause +
				"（必ず走るように直すか、" + declarationFile + " の " + w.name + " の skippableJobs に " + found.job + " の理由を書いてください）"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(reasons)) {
		if readable && !skipped[name] {
			problems = append(problems, &detailError{errSkipUnused, w.name + ": " + name +
				"（飛ばされうる job ではないので、" + declarationFile + " の skippableJobs から消してください）"})
		}
	}
	return problems
}

func (s workflowSet) inspectMise(w workflow, check *prCheck) []error {
	if check.paths == nil || slices.ContainsFunc(miseFiles, check.watched.matches) {
		return nil
	}
	user, found := s.miseUser(w, nil)
	switch {
	case !found:
		return nil
	case user == w.name:
		return []error{&detailError{errMiseUnwatched, w.name}}
	}
	return []error{&detailError{errMiseUnwatched, w.name + "（呼び出しの先の " + user + " が使っています）"}}
}

func (s workflowSet) miseUser(w workflow, callers []string) (string, bool) {
	if w.usesMise() {
		return w.name, true
	}
	jobs, err := w.jobs()
	if err != nil {
		return "", false
	}
	callers = append(slices.Clone(callers), w.name)
	for _, j := range jobs {
		called, found := s[strings.TrimPrefix(j.calls, localCallPrefix)]
		if !found || slices.Contains(callers, called.name) {
			continue
		}
		if user, uses := s.miseUser(called, callers); uses {
			return user, true
		}
	}
	return "", false
}

func (s workflowSet) examine(w workflow, callers []string) ([]skippableJob, []error) {
	jobs, err := w.jobs()
	if err != nil {
		return nil, []error{err}
	}
	graph := newJobGraph(jobs)
	callers = append(slices.Clone(callers), w.name)
	var skippable []skippableJob
	var problems []error
	for _, j := range jobs {
		if j.tolerates {
			problems = append(problems, &detailError{errJobTolerant, w.name + ": " + j.name + "（continue-on-error を外してください）"})
		}
		skip := graph.skip(j.name)
		if skip.elsewhere {
			if len(j.needs) == 0 {
				problems = append(problems, &detailError{errJobElsewhere, w.name + ": " + j.name + ": " + skip.cause +
					"（pull request でも走るように直すか、検査の job を needs で待ってください）"})
			}
			continue
		}
		if skip.cause != "" {
			skippable = append(skippable, skippableJob{job: j.name, cause: skip.cause})
		}
		if j.calls != "" {
			inner, broken := s.examineCall(w, j, callers)
			skippable = append(skippable, inner...)
			problems = append(problems, broken...)
		}
	}
	return skippable, problems
}

func (s workflowSet) examineCall(w workflow, j job, callers []string) ([]skippableJob, []error) {
	name, local := strings.CutPrefix(j.calls, localCallPrefix)
	if !local {
		return nil, []error{&detailError{errJobUnread, w.name + ": " + j.name + ": " + j.calls + "（このリポジトリの workflow にしてください）"}}
	}
	called, found := s[name]
	if !found || slices.Contains(callers, name) {
		return nil, []error{&detailError{errJobForm, w.name + ": " + j.name + ": 無いか循環している呼び出しです: " + j.calls}}
	}
	inner, problems := s.examine(called, callers)
	skippable := make([]skippableJob, 0, len(inner))
	for _, deep := range inner {
		skippable = append(skippable, skippableJob{job: j.name, cause: "呼び出す " + name + " の " + deep.job + ": " + deep.cause})
	}
	return skippable, problems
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
