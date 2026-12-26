package main

import (
	"regexp"
	"slices"
	"strings"
)

// 空白の範囲は \s より広く、印を撤去する scripts/setup/lib/markers.ts と揃える。
const spaceClass = `[\t-\r\x{FEFF}\p{Z}]`

var (
	allowedPrefixes = []string{
		"README.md",
		"README.ja.md", // doc-pair:line
		"docs/get-started/",
	}

	checkedPrefixes = []string{
		"docs/adr/",
		"docs/design/",
		"docs/spec/",
		"docs/project/",
		"docs/maintenance/",
		"docs/rules.md",
		"docs/architecture.md",
		"docs/decisions.md",
		"docs/index.md",
		".makefiles/README.md",
		".makefiles/README.ja.md", // doc-pair:line
	}

	// doc-pair:replace-begin
	layerReadmePattern = regexp.MustCompile(`^(?:internal|pkg)/.*README(?:\.ja)?\.md$`)
	// doc-pair:replace-with
	// = layerReadmePattern = regexp.MustCompile(`^(?:internal|pkg)/.*README\.md$`)
	// doc-pair:replace-end

	premisePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:this|the|our)` + spaceClass + `+(?:template|boilerplate|scaffold)\b`),
		regexp.MustCompile(`(?i)\badopters?\b`),
		regexp.MustCompile(`(?i)\btemplate-derived\b`),
		regexp.MustCompile(`(?i)\bdownstream` + spaceClass + `+users?\b`),
		regexp.MustCompile(`この(?:テンプレート|ボイラープレート|雛形)`),
		regexp.MustCompile(`本(?:テンプレート|ボイラープレート)`),
	}
)

type finding struct {
	file string
	line int
	text string
}

type span struct {
	start int
	end   int
}

func isChecked(file string) bool {
	if !strings.HasSuffix(file, ".md") || hasAnyPrefix(file, allowedPrefixes) {
		return false
	}

	// doc-pair:begin
	if canonical, ok := strings.CutSuffix(file, ".ja.md"); ok && strings.HasPrefix(file, "docs/") {
		return hasAnyPrefix(canonical+".md", checkedPrefixes)
	}
	// doc-pair:end

	return hasAnyPrefix(file, checkedPrefixes) || layerReadmePattern.MatchString(file)
}

func hasAnyPrefix(file string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(file, prefix) })
}

func premisePhrases(line string) []span {
	phrases := make([]span, 0, len(premisePatterns))

	for _, pattern := range premisePatterns {
		phrases = append(phrases, spansOf(pattern, line)...)
	}

	return phrases
}

func spansOf(pattern *regexp.Regexp, text string) []span {
	found := pattern.FindAllStringIndex(text, -1)
	spans := make([]span, 0, len(found))

	for _, at := range found {
		spans = append(spans, span{at[0], at[1]})
	}

	return spans
}

func inspect(file, surviving string, allowed []allowance) []finding {
	var findings []finding

	for i, text := range strings.Split(surviving, "\n") {
		if hasForbiddenPhrase(file, text, allowed) {
			findings = append(findings, finding{file: file, line: i + 1, text: text})
		}
	}

	return findings
}

func hasForbiddenPhrase(file, text string, allowed []allowance) bool {
	permitted := allowedSpans(file, text, allowed)

	return slices.ContainsFunc(premisePhrases(text), func(phrase span) bool {
		return !slices.ContainsFunc(permitted, func(outer span) bool { return outer.contains(phrase) })
	})
}

func allowedSpans(file, text string, allowed []allowance) []span {
	var spans []span

	for _, entry := range allowed {
		if entry.file == file {
			spans = append(spans, spansOf(regexp.MustCompile(regexp.QuoteMeta(entry.contains)), text)...)
		}
	}

	return spans
}

func (s span) contains(inner span) bool { return s.start <= inner.start && inner.end <= s.end }
