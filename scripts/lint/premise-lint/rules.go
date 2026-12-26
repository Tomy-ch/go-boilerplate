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

func hasPremisePhrase(line string) bool {
	return slices.ContainsFunc(premisePatterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(line) })
}

func inspect(file, surviving string, allowed []allowance) []finding {
	var findings []finding

	for i, text := range strings.Split(surviving, "\n") {
		if hasPremisePhrase(text) && !isAllowed(file, text, allowed) {
			findings = append(findings, finding{file: file, line: i + 1, text: text})
		}
	}

	return findings
}

func isAllowed(file, text string, allowed []allowance) bool {
	return slices.ContainsFunc(allowed, func(entry allowance) bool {
		return entry.file == file && strings.Contains(text, entry.contains)
	})
}
