package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	quietPrefix      = "ai-"
	quietWrapperRule = "ai-%"
)

var (
	phonyPattern     = regexp.MustCompile(`^\.PHONY:` + space + `*(` + lineChar + `+)$`)
	rulePattern      = regexp.MustCompile(`^([A-Za-z0-9_%.+/ -]+):(?:[^=]|$)`)
	makeCallPattern  = regexp.MustCompile(`^make(?:` + space + `|$)`)
	makeTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_%.<>{},*/-]+$`)

	declaredSymbols = strings.NewReplacer("$", "", "^", "", `\`, "")
)

type makeTargetPattern struct {
	name     string
	pattern  *regexp.Regexp
	declared string
}

type makeTargetIndex struct {
	exact        map[string]bool
	patterns     []makeTargetPattern
	quietWrapper bool
}

func newMakeTargetIndex(contents []string) *makeTargetIndex {
	index := &makeTargetIndex{exact: map[string]bool{}}

	for _, content := range contents {
		for line := range strings.SplitSeq(content, "\n") {
			for _, name := range declaredTargets(line) {
				index.add(name)
			}
		}
	}

	return index
}

func declaredTargets(line string) []string {
	if phony := phonyPattern.FindStringSubmatch(line); phony != nil {
		names, _, _ := strings.Cut(phony[1], "##")

		return strings.FieldsFunc(names, isSpace)
	}

	if rule := rulePattern.FindStringSubmatch(line); rule != nil {
		return strings.FieldsFunc(rule[1], isSpace)
	}

	return nil
}

func (m *makeTargetIndex) add(name string) {
	switch {
	case strings.HasPrefix(name, "."):
	case name == quietWrapperRule:
		m.quietWrapper = true
	case strings.Contains(name, "%"):
		parts := strings.Split(name, "%")

		quoted := make([]string, 0, len(parts))
		for _, part := range parts {
			quoted = append(quoted, regexp.QuoteMeta(part))
		}

		m.patterns = append(m.patterns, makeTargetPattern{
			name:     name,
			pattern:  regexp.MustCompile("^" + strings.Join(quoted, ".+") + "$"),
			declared: declaredSymbols.Replace(strings.Join(parts, ".+")),
		})
	default:
		m.exact[name] = true
	}
}

func (m *makeTargetIndex) names() []string {
	names := slices.Collect(maps.Keys(m.exact))
	for _, pattern := range m.patterns {
		names = append(names, pattern.name)
	}

	slices.Sort(names)

	return slices.Compact(names)
}

func (m *makeTargetIndex) forms(name string) []string {
	if !m.quietWrapper || strings.HasPrefix(name, quietPrefix) {
		return []string{name}
	}

	return []string{name, quietPrefix + name}
}

func (m *makeTargetIndex) exists(target string) bool {
	return !slices.ContainsFunc(expandBraces(target), func(candidate string) bool {
		if m.matches(candidate) {
			return false
		}

		inner, quiet := strings.CutPrefix(candidate, quietPrefix)

		return !m.quietWrapper || !quiet || !m.matches(inner)
	})
}

func (m *makeTargetIndex) matches(candidate string) bool {
	if m.exact[candidate] ||
		slices.ContainsFunc(m.patterns, func(p makeTargetPattern) bool { return p.pattern.MatchString(candidate) }) {
		return true
	}

	if !hasWildcard(candidate) {
		return false
	}

	pattern := placeholderPattern(candidate, acrossSegments)

	for name := range m.exact {
		if pattern.MatchString(name) {
			return true
		}
	}

	return slices.ContainsFunc(m.patterns, func(p makeTargetPattern) bool { return pattern.MatchString(p.declared) })
}

func makeTargetsIn(span string) []string {
	if !makeCallPattern.MatchString(span) {
		return nil
	}

	var targets []string

	for _, token := range strings.FieldsFunc(span, isSpace)[1:] {
		if strings.HasPrefix(token, "-") {
			continue
		}

		if !makeTokenPattern.MatchString(token) {
			break
		}

		targets = append(targets, token)
	}

	return targets
}
