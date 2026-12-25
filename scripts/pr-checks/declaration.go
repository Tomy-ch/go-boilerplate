package main

import (
	"encoding/json/v2"
	"regexp"
	"strconv"
	"strings"
)

var workflowFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.ya?ml$`)

type declaredCheck struct {
	Name              string   `json:"name"`
	Workflow          string   `json:"workflow"`
	Paths             []string `json:"paths"`
	Branches          []string `json:"branches"`
	Always            *string  `json:"always"`
	Removable         *string  `json:"removable"`
	SkipUnfilteredRun *string  `json:"skipUnfilteredRun"`
}

type prCheck struct {
	name              string
	paths             []string
	branches          []string
	always            string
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
	return decls, decls.validate()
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
	if err := inspectList("branches", d.Branches); err != nil {
		return nil, err
	}
	return &prCheck{
		name: d.Name, paths: d.Paths, branches: d.Branches, always: always, removable: removable,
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
