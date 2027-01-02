package main

import (
	"regexp"
	"slices"
	"strings"
)

const (
	canonicalSuffix   = ".md"
	translationSuffix = ".ja.md"
	docsPrefix        = "docs/"
	adrPrefix         = "docs/adr/"
)

var (
	translationExclusions = []translationExclusion{
		{prefix: "docs/spec/", reason: "feature specifications are intentionally English-only"},
	}

	layerReadmePattern = regexp.MustCompile(`^(?:internal|pkg)/.*/README\.md$`)
)

type translationExclusion struct {
	prefix string
	reason string
}

func checkTranslations(files []string) []finding {
	present := toSet(files)

	return slices.Concat(
		checkLayerReadmes(files, present),
		checkMissingTranslations(files, present),
		checkOrphanTranslations(files, present),
		checkTranslationExclusions(files),
	)
}

func checkLayerReadmes(files []string, present map[string]bool) []finding {
	var findings []finding

	for _, file := range files {
		if layerReadmePattern.MatchString(file) && !present[toTranslation(file)] {
			findings = append(findings, finding{file, "missing README.ja.md"})
		}
	}

	return findings
}

func checkMissingTranslations(files []string, present map[string]bool) []finding {
	var findings []finding

	for _, file := range files {
		if translation, ok := expectedTranslation(file); ok && !present[translation] {
			findings = append(findings, finding{file, "missing " + translation})
		}
	}

	return findings
}

func checkOrphanTranslations(files []string, present map[string]bool) []finding {
	var findings []finding

	for _, file := range files {
		if !strings.HasPrefix(file, docsPrefix) || strings.HasPrefix(file, adrPrefix) ||
			!strings.HasSuffix(file, translationSuffix) || isGenerated(file) {
			continue
		}

		canonical := strings.TrimSuffix(file, translationSuffix) + canonicalSuffix
		if translation, ok := expectedTranslation(canonical); !ok || translation != file || !present[canonical] {
			findings = append(findings, finding{file, "orphan translation for " + canonical})
		}
	}

	return findings
}

func checkTranslationExclusions(files []string) []finding {
	var findings []finding

	for _, exclusion := range translationExclusions {
		if !slices.ContainsFunc(files, func(file string) bool { return strings.HasPrefix(file, exclusion.prefix) }) {
			findings = append(findings, finding{exclusion.prefix, "stale translation exclusion"})
		}
	}

	return findings
}

func expectedTranslation(file string) (string, bool) {
	if !strings.HasPrefix(file, docsPrefix) || !strings.HasSuffix(file, canonicalSuffix) ||
		strings.HasSuffix(file, translationSuffix) || strings.HasPrefix(file, adrPrefix) ||
		isGenerated(file) || isTranslationExcluded(file) {
		return "", false
	}

	return toTranslation(file), true
}

func isTranslationExcluded(file string) bool {
	return slices.ContainsFunc(translationExclusions, func(exclusion translationExclusion) bool {
		return strings.HasPrefix(file, exclusion.prefix)
	})
}

func toTranslation(file string) string {
	return strings.TrimSuffix(file, canonicalSuffix) + translationSuffix
}
