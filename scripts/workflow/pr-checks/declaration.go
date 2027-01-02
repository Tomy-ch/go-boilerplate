package main

import (
	"encoding/json/v2"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var workflowFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.ya?ml$`)

type declaredCheck struct {
	Name              string            `json:"name"`
	Workflow          string            `json:"workflow"`
	Paths             []string          `json:"paths"`
	PathsReason       *string           `json:"pathsReason"`
	AbsentPaths       map[string]string `json:"absentPaths"`
	Branches          []string          `json:"branches"`
	Always            *string           `json:"always"`
	SkippableJobs     map[string]string `json:"skippableJobs"`
	Removable         *string           `json:"removable"`
	SkipUnfilteredRun *string           `json:"skipUnfilteredRun"`
}

type prCheck struct {
	name              string
	paths             []string
	absentPaths       map[string]string
	branches          []string
	always            string
	skippableJobs     map[string]string
	removable         string
	watched           filter
	targets           filter
	skipUnfilteredRun string
}

type declarations struct {
	names  []string
	checks map[string]*prCheck
}

func parseDeclarations(data string) (*declarations, error) {
	var file struct {
		Checks []declaredCheck `json:"checks"`
	}
	if err := json.Unmarshal([]byte(data), &file, json.RejectUnknownMembers(true)); err != nil {
		return nil, &detailError{errSyntax, err.Error()}
	}
	decls := &declarations{checks: map[string]*prCheck{}}
	labels := map[string]bool{}
	for i, declared := range file.Checks {
		check, err := declared.read()
		if err != nil {
			return nil, &detailError{err, strconv.Itoa(i+1) + " 件目の検査 " + strconv.Quote(declared.Workflow)}
		}
		if decls.checks[declared.Workflow] != nil {
			return nil, &detailError{errDuplicate, "workflow " + declared.Workflow}
		}
		if labels[declared.Name] {
			return nil, &detailError{errDuplicate, "name " + declared.Name}
		}
		labels[declared.Name] = true
		decls.names = append(decls.names, declared.Workflow)
		decls.checks[declared.Workflow] = check
	}
	err := decls.validate()
	return decls, err
}

func (d declaredCheck) read() (*prCheck, error) {
	if !workflowFileRe.MatchString(d.Workflow) {
		return nil, &detailError{errSyntax, "workflow には workflow のファイル名を書いてください"}
	}
	if strings.TrimSpace(d.Name) == "" {
		return nil, &detailError{errSyntax, "name には検査の名前を書いてください"}
	}
	always, err := readReason("always", d.Always)
	if err != nil {
		return nil, err
	}
	removable, err := readReason("removable", d.Removable)
	if err != nil {
		return nil, err
	}
	skipUnfilteredRun, err := readReason("skipUnfilteredRun", d.SkipUnfilteredRun)
	if err != nil {
		return nil, err
	}
	if err := inspectList("paths", d.Paths); err != nil {
		return nil, err
	}
	if _, err := readReason("pathsReason", d.PathsReason); err != nil {
		return nil, err
	}
	if d.PathsReason != nil && d.Paths == nil {
		return nil, &detailError{errSyntax, "pathsReason は paths のある検査にだけ書けます"}
	}
	if err := inspectList("branches", d.Branches); err != nil {
		return nil, err
	}
	if err := inspectReasons("absentPaths", d.AbsentPaths); err != nil {
		return nil, err
	}
	for _, declared := range slices.Sorted(maps.Keys(d.AbsentPaths)) {
		if !slices.Contains(d.Paths, declared) {
			return nil, &detailError{errSyntax, "absentPaths の " + declared + " が paths にありません"}
		}
	}
	if err := inspectReasons("skippableJobs", d.SkippableJobs); err != nil {
		return nil, err
	}
	return &prCheck{
		name: d.Name, paths: d.Paths, absentPaths: d.AbsentPaths, branches: d.Branches, always: always,
		skippableJobs: d.SkippableJobs, removable: removable,
		skipUnfilteredRun: skipUnfilteredRun,
	}, nil
}

func readReason(key string, value *string) (string, error) {
	if value == nil {
		return "", nil
	}
	if strings.TrimSpace(*value) == "" {
		return "", &detailError{errSyntax, key + " には理由を書いてください"}
	}
	return *value, nil
}

func inspectReasons(key string, reasons map[string]string) error {
	if reasons != nil && len(reasons) == 0 {
		return &detailError{errSyntax, key + " が空です"}
	}
	for _, subject := range slices.Sorted(maps.Keys(reasons)) {
		if strings.TrimSpace(reasons[subject]) == "" {
			return &detailError{errSyntax, key + " の " + strconv.Quote(subject) + " には理由を書いてください"}
		}
	}
	return nil
}

func inspectList(key string, items []string) error {
	if items != nil && len(items) == 0 {
		return &detailError{errSyntax, key + " が空です"}
	}
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item] {
			return &detailError{errDuplicate, key + " の " + item}
		}
		seen[item] = true
	}
	return nil
}

func (d *declarations) inspectPaths(root fs.FS) []error {
	var problems []error
	for _, name := range d.names {
		check := d.checks[name]
		for _, declared := range check.paths {
			gone := missingFrom(root, declared)
			if _, excused := check.absentPaths[declared]; gone == "" || excused {
				continue
			}
			problems = append(problems, &detailError{errPathGone, name + ": " + declared + ": " + gone +
				"（" + declarationFile + " の " + name + " の paths を直すか、実在しない理由を absentPaths に書いてください）"})
		}
	}
	return problems
}

func missingFrom(root fs.FS, declared string) string {
	special := strings.IndexAny(declared, "*?+[")
	if special < 0 {
		if info, err := fs.Stat(root, declared); err != nil || info.IsDir() {
			return "この名前のファイルがありません"
		}
		return ""
	}
	dir := path.Dir(declared[:special])
	if info, err := fs.Stat(root, dir); err != nil || !info.IsDir() {
		return "ディレクトリ " + dir + " がありません"
	}
	return ""
}

func (d *declarations) validate() error {
	if len(d.names) == 0 {
		return &detailError{errSyntax, "検査が 1 つも宣言されていません"}
	}
	for _, name := range d.names {
		if err := d.checks[name].validate(); err != nil {
			return &detailError{err, name}
		}
	}
	return nil
}

func (c *prCheck) validate() error {
	conditional := c.paths != nil || c.branches != nil
	if conditional == (c.always != "") {
		return &detailError{errCondition, "paths / branches か always のどちらか一方が要ります"}
	}
	if c.branches != nil {
		targets, err := compileFilter(c.branches)
		if err != nil {
			return err
		}
		c.targets = targets
	}
	if c.paths != nil {
		watched, err := compileFilter(c.paths)
		if err != nil {
			return err
		}
		c.watched = watched
	}
	return nil
}
