package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	docRoutesFile = ".agents/doc-router/routes.conf"
	entrySpan     = 6

	// 空白の範囲は \s より広い。全角の空白や U+FEFF を挟んだ注釈を見落とすと、-write が二重に補う。
	spaceClass = `[\t-\r\x{FEFF}\p{Z}]`
)

var (
	generatedDocPrefixes = []string{
		"docs/openapi/", "docs/coverage/", "docs/db-schema/", "docs/godoc/", "docs/portal/",
	}
	generatedSuffixes = []string{".gen.go", ".gen.sql", ".sql.go", ".gen.yaml"}

	eligiblePattern      = regexp.MustCompile(`\.(?:md|go|sql|ya?ml|[cm]?js|ts)$`)
	adrFilePattern       = regexp.MustCompile(`^docs/adr/(\d{4})-(.+)\.md$`)
	referencePattern     = regexp.MustCompile(`ADR-(\d{4})`)
	pathReferencePattern = regexp.MustCompile(`adr/(\d{4})-([a-z0-9-]+)(\.ja)?\.md`)
	annotationPattern    = regexp.MustCompile(`^\(([-a-z0-9]+)\)`)

	entryKindPattern   = regexp.MustCompile(`^[ \t]*(?:-[ \t]+)?kind:[ \t]*["']?adr["']?[ \t]*$`)
	entryIndentPattern = regexp.MustCompile(`^[ \t]*(?:-[ \t]+)?`)
	nextEntryPattern   = regexp.MustCompile(`^` + spaceClass + `*-` + spaceClass)
	entryIDPattern     = regexp.MustCompile(`^` + spaceClass + `*id:` + spaceClass + `*["']?(\d{4})["']?` + spaceClass + `*$`)
	entrySlugPattern   = regexp.MustCompile(`^` + spaceClass + `*slug:` + spaceClass + `*["']?([a-z0-9-]+)["']?` + spaceClass + `*$`)
)

type finding struct {
	file    string
	message string
}

type adrIndex map[string]string

func (f finding) String() string { return f.file + ": " + f.message }

func newADRIndex(files []string) adrIndex {
	index := adrIndex{}

	for _, file := range files {
		if matched := adrFilePattern.FindStringSubmatch(file); matched != nil {
			index[matched[1]] = matched[2]
		}
	}

	return index
}

func (a adrIndex) numberOf(slug string) (string, bool) {
	var (
		found string
		ok    bool
	)

	for number, candidate := range a {
		if candidate == slug && number > found {
			found, ok = number, true
		}
	}

	return found, ok
}

func isGenerated(file string) bool {
	return hasAnyPrefix(file, generatedDocPrefixes) ||
		slices.ContainsFunc(generatedSuffixes, func(suffix string) bool { return strings.HasSuffix(file, suffix) })
}

func hasAnyPrefix(file string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(file, prefix) })
}

func isEligible(file string) bool {
	return eligiblePattern.MatchString(file) &&
		!strings.HasSuffix(file, ".test.ts") &&
		!isGenerated(file) &&
		file != "AGENTS.md"
}

func normalizeReferences(source string, adrs adrIndex) string {
	var out strings.Builder

	last := 0

	for _, loc := range referencePattern.FindAllStringSubmatchIndex(source, -1) {
		slug, ok := adrs[source[loc[2]:loc[3]]]
		if !ok || strings.HasPrefix(trimLeadingSpace(source[loc[1]:]), "(") {
			continue
		}

		out.WriteString(source[last:loc[1]] + " (" + slug + ")")
		last = loc[1]
	}

	return out.String() + source[last:]
}

func trimLeadingSpace(s string) string { return strings.TrimLeftFunc(s, isSpace) }

func isSpace(r rune) bool {
	return (r >= '\t' && r <= '\r') || r == '\uFEFF' || unicode.Is(unicode.Z, r)
}

func checkReferences(file, source string, adrs adrIndex) []finding {
	var findings []finding

	for _, loc := range referencePattern.FindAllStringSubmatchIndex(source, -1) {
		number := source[loc[2]:loc[3]]

		slug, ok := adrs[number]
		if !ok {
			findings = append(findings, finding{file, "ADR-" + number + " does not exist"})

			continue
		}

		annotation := annotationPattern.FindStringSubmatch(trimLeadingSpace(source[loc[1]:]))
		if annotation == nil || annotation[1] != slug {
			findings = append(findings, finding{file, fmt.Sprintf("ADR-%s must include (%s)", number, slug)})
		}
	}

	return findings
}

func checkPathReferences(file, source string, adrs adrIndex) []finding {
	var findings []finding

	for _, matched := range pathReferencePattern.FindAllStringSubmatch(source, -1) {
		reference, number := matched[0], matched[1]

		slug, ok := adrs[number]

		switch {
		case !ok:
			findings = append(findings, finding{
				file, fmt.Sprintf("ADR-%s does not exist (referenced as %s)", number, reference),
			})
		case slug != matched[2]:
			findings = append(findings, finding{
				file, fmt.Sprintf("%s must be %s-%s%s.md", reference, number, slug, matched[3]),
			})
		}
	}

	return findings
}

func checkStructuredReferences(file, source string, adrs adrIndex) []finding {
	var findings []finding

	lines := strings.Split(source, "\n")
	for i, line := range lines {
		if !entryKindPattern.MatchString(line) {
			continue
		}

		indent := len(entryIndentPattern.FindString(line))
		entry := entryFields(lines[i+1:], indent)
		id := firstMatch(entry, entryIDPattern)
		slug := firstMatch(entry, entrySlugPattern)

		if message := structuredMismatch(id, slug, adrs); message != "" {
			findings = append(findings, finding{file, fmt.Sprintf("L%d: %s", i+1, message)})
		}
	}

	return findings
}

func entryFields(following []string, indent int) []string {
	window := following[:min(entrySpan, len(following))]

	stop := slices.IndexFunc(window, func(line string) bool {
		return nextEntryPattern.MatchString(line) || indentWidth(line) < indent
	})
	if stop < 0 {
		return window
	}

	return window[:stop]
}

func indentWidth(line string) int {
	body := trimLeadingSpace(line)
	if body == "" {
		return -1
	}

	return utf8.RuneCountInString(line) - utf8.RuneCountInString(body)
}

func firstMatch(lines []string, pattern *regexp.Regexp) string {
	for _, line := range lines {
		if matched := pattern.FindStringSubmatch(line); matched != nil {
			return matched[1]
		}
	}

	return ""
}

func structuredMismatch(id, slug string, adrs adrIndex) string {
	if id == "" || slug == "" {
		return "kind: adr entry must carry both id and slug"
	}

	actual, exists := adrs[id]
	if actual == slug {
		return ""
	}

	if expected, ok := adrs.numberOf(slug); ok {
		return fmt.Sprintf("slug %s is id %q, not %q", slug, expected, id)
	}

	if exists {
		return fmt.Sprintf("id %q is slug %s, not %s", id, actual, slug)
	}

	return fmt.Sprintf("id %q and slug %s both name no ADR", id, slug)
}

func checkDocRoutes(source string, present map[string]bool) []finding {
	var findings []finding

	for i, line := range strings.Split(source, "\n") {
		body, _, _ := strings.Cut(line, "#")

		glob, docs, ok := strings.Cut(body, "=")
		if !ok || strings.TrimFunc(glob, isSpace) == "" {
			continue
		}

		for doc := range strings.SplitSeq(docs, ",") {
			if doc = strings.TrimFunc(doc, isSpace); doc != "" && !present[doc] {
				findings = append(findings, finding{
					docRoutesFile, fmt.Sprintf("L%d: routes to %s, which does not exist", i+1, doc),
				})
			}
		}
	}

	return findings
}

func checkHeading(file, source string) []finding {
	matched := adrFilePattern.FindStringSubmatch(file)
	if matched == nil {
		return nil
	}

	heading := regexp.MustCompile(`(?m)^# ADR-` + matched[1] + `\b`)
	if heading.MatchString(source) {
		return nil
	}

	return []finding{{file, "ADR filename and H1 disagree"}}
}
