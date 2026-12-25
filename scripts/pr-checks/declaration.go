package main

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	sectionRe = regexp.MustCompile(`^\[check\."([A-Za-z0-9._-]+\.ya?ml)"\]$`)
	stringRe  = regexp.MustCompile(`^"([^"\\]*)"$`)
)

type prCheck struct {
	paths     []string
	branches  []string
	always    string
	removable string
	watched   filter
	targets   filter
}

type declarations struct {
	names  []string
	checks map[string]*prCheck
}

func parseDeclarations(data string) (*declarations, error) {
	decls := &declarations{checks: map[string]*prCheck{}}
	var current *prCheck

	lines := strings.Split(data, "\n")
	for i := 0; i < len(lines); i++ {
		line := stripDeclarationComment(lines[i])
		if line == "" {
			continue
		}
		at := strconv.Itoa(i+1) + " 行目: " + line
		if m := sectionRe.FindStringSubmatch(line); m != nil {
			if decls.checks[m[1]] != nil {
				return nil, &detailError{errDuplicate, at}
			}
			current = &prCheck{}
			decls.names = append(decls.names, m[1])
			decls.checks[m[1]] = current
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || current == nil {
			return nil, &detailError{errSyntax, at}
		}
		value, last := joinArray(lines, i, strings.TrimSpace(value))
		if err := current.assign(strings.TrimSpace(key), value); err != nil {
			return nil, &detailError{err, at}
		}
		i = last
	}
	return decls, decls.validate()
}

func stripDeclarationComment(line string) string {
	quoted := false
	for i, r := range line {
		if r == '"' {
			quoted = !quoted
		}
		if r == '#' && !quoted {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func joinArray(lines []string, i int, value string) (string, int) {
	if !strings.HasPrefix(value, "[") {
		return value, i
	}
	for !strings.HasSuffix(value, "]") && i+1 < len(lines) {
		i++
		value += " " + stripDeclarationComment(lines[i])
		value = strings.TrimSpace(value)
	}
	return value, i
}

func parseArray(value string) ([]string, bool) {
	rest, opened := strings.CutPrefix(value, "[")
	rest, closed := strings.CutSuffix(rest, "]")
	if !opened || !closed {
		return nil, false
	}
	var items []string
	for rest = strings.TrimSpace(rest); rest != ""; {
		item, tail, more := strings.Cut(rest, ",")
		m := stringRe.FindStringSubmatch(strings.TrimSpace(item))
		if m == nil {
			return nil, false
		}
		items = append(items, m[1])
		rest = strings.TrimSpace(tail)
		if !more {
			break
		}
	}
	return items, len(items) > 0
}

func (c *prCheck) assign(key, value string) error {
	switch key {
	case "paths":
		return assignList(&c.paths, value)
	case "branches":
		return assignList(&c.branches, value)
	case "always":
		return assignReason(&c.always, key, value)
	case "removable":
		return assignReason(&c.removable, key, value)
	default:
		return &detailError{errSyntax, "知らないキー " + key}
	}
}

func assignReason(target *string, key, value string) error {
	m := stringRe.FindStringSubmatch(value)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		return &detailError{errSyntax, key + " には理由を書いてください"}
	}
	if *target != "" {
		return &detailError{errDuplicate, key}
	}
	*target = m[1]
	return nil
}

func assignList(target *[]string, value string) error {
	if *target != nil {
		return &detailError{errDuplicate, "同じキー"}
	}
	items, ok := parseArray(value)
	if !ok {
		return &detailError{errSyntax, "空でない文字列の配列が要ります"}
	}
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item] {
			return &detailError{errDuplicate, item}
		}
		seen[item] = true
	}
	*target = items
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
