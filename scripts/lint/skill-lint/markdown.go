package main

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	space    = `[\s\v\p{Z}\x{FEFF}]`
	lineChar = `[^\n\r\x{2028}\x{2029}]`

	frontmatterFence = "---"
)

var (
	fencePattern          = regexp.MustCompile("^" + space + "*(`{3,}|~{3,})(" + lineChar + "*)$")
	frontmatterKeyPattern = regexp.MustCompile(`^([A-Za-z0-9_-]+):` + space + `*(` + lineChar + `*)$`)
	numberedHeading       = regexp.MustCompile(`^#{2,6}` + space + `+(\d+)\.(?:` + space + `|$)`)
	sectionRefPattern     = regexp.MustCompile("`([a-z0-9][a-z0-9-]*)`" + space + "*(?:の" + space + "*)?(?:§|[Ss]ection" + space + `+)(\d+)`)
	leadingSpace          = regexp.MustCompile("^" + space)
)

type sourceLine struct {
	text   string
	number int
}

type sectionRef struct {
	skill   string
	section float64
}

func isSpace(r rune) bool {
	return (r >= '\t' && r <= '\r') || r == '\uFEFF' || unicode.Is(unicode.Z, r)
}

func trimSpace(text string) string {
	return strings.TrimFunc(text, isSpace)
}

func linesOutsideFence(content string) []sourceLine {
	var (
		lines []sourceLine
		fence string
	)

	for i, text := range strings.Split(content, "\n") {
		marker := fencePattern.FindStringSubmatch(text)

		switch {
		case fence != "":
			if marker != nil && strings.HasPrefix(marker[1], fence) && trimSpace(marker[2]) == "" {
				fence = ""
			}
		case marker != nil:
			fence = marker[1]
		default:
			lines = append(lines, sourceLine{text: text, number: i + 1})
		}
	}

	return lines
}

func inlineCode(line string) []string {
	var spans []string

	for {
		opening := strings.IndexByte(line, '`')
		if opening < 0 {
			return spans
		}

		line = line[opening:]
		body := strings.TrimLeft(line, "`")

		closing := strings.IndexByte(body, '`')
		if closing < 0 {
			return spans
		}

		spans = append(spans, trimSpace(body[:closing]))

		rest := body[closing:]
		openingRun := len(line) - len(body)
		closingRun := len(rest) - len(strings.TrimLeft(rest, "`"))
		line = rest[min(openingRun, closingRun):]
	}
}

func splitFrontmatter(content string) ([]string, bool) {
	lines := strings.Split(content, "\n")
	if lines[0] != frontmatterFence {
		return nil, false
	}

	for i, line := range lines[1:] {
		if line == frontmatterFence {
			return lines[1 : i+1], true
		}
	}

	return nil, false
}

func parseFrontmatterKeys(lines []string) map[string]string {
	keys := map[string]string{}

	for i, line := range lines {
		matched := frontmatterKeyPattern.FindStringSubmatch(line)
		if matched == nil {
			continue
		}

		value := trimSpace(matched[2])

		switch value {
		case ">-", ">", "|", "|-":
			value = foldScalar(lines[i+1:])
		}

		keys[matched[1]] = value
	}

	return keys
}

func foldScalar(following []string) string {
	var folded []string

	for _, line := range following {
		trimmed := trimSpace(line)
		if trimmed != "" && !leadingSpace.MatchString(line) {
			break
		}

		folded = append(folded, trimmed)
	}

	return trimSpace(strings.Join(folded, " "))
}

func numberedSections(content string) map[float64]bool {
	sections := map[float64]bool{}

	for _, line := range linesOutsideFence(content) {
		if matched := numberedHeading.FindStringSubmatch(line.text); matched != nil {
			sections[sectionNumber(matched[1])] = true
		}
	}

	return sections
}

func sectionRefs(line string) []sectionRef {
	found := sectionRefPattern.FindAllStringSubmatch(line, -1)
	refs := make([]sectionRef, 0, len(found))

	for _, matched := range found {
		refs = append(refs, sectionRef{skill: matched[1], section: sectionNumber(matched[2])})
	}

	return refs
}

func sectionNumber(digits string) float64 {
	number, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		return math.Inf(1)
	}

	return number
}
