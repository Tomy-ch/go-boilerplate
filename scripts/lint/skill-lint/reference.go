package main

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

const ignoreDirective = "<!-- skill-lint-ignore -->"

var configFilePattern = regexp.MustCompile(`^[.\w][\w.-]*\.(?:ya?ml|toml|json)$`)

type referenceResolver interface {
	makeTargetExists(target string) bool
	repoPathExists(candidate, fromDir string) bool
	configFileExists(name string) bool
	asRepoPath(span string) (string, bool)
}

type sectionIndex map[string]map[int]bool

func checkReferences(file, content string, resolver referenceResolver) []finding {
	var findings []finding

	for _, line := range checkedLines(content) {
		for _, span := range inlineCode(line.text) {
			for _, target := range makeTargetsIn(span) {
				if !resolver.makeTargetExists(target) {
					findings = append(findings, finding{
						file, line.number, "make-ref", "存在しない make ターゲットを参照しています: `make " + target + "`",
					})
				}
			}

			if message := missingPath(span, path.Dir(file), resolver); message != "" {
				findings = append(findings, finding{file, line.number, "path-ref", message})
			}
		}
	}

	return findings
}

func checkedLines(content string) []sourceLine {
	return slices.DeleteFunc(linesOutsideFence(content), func(line sourceLine) bool {
		return strings.Contains(line.text, ignoreDirective)
	})
}

func missingPath(span, fromDir string, resolver referenceResolver) string {
	if repoPath, ok := resolver.asRepoPath(span); ok {
		if resolver.repoPathExists(repoPath, fromDir) {
			return ""
		}

		return "存在しないパスを参照しています: `" + span + "`"
	}

	if configFilePattern.MatchString(span) && !resolver.configFileExists(span) {
		return "リポジトリに存在しない設定ファイルを参照しています: `" + span + "`"
	}

	return ""
}

func checkSectionReferences(file, content string, sections sectionIndex) []finding {
	var findings []finding

	for _, line := range checkedLines(content) {
		for _, ref := range sectionRefs(line.text) {
			declared := sections[ref.skill]
			if len(declared) == 0 || declared[ref.section] {
				continue
			}

			findings = append(findings, finding{
				file, line.number, "section-ref",
				fmt.Sprintf("`%s` に存在しない節を参照しています: §%d（実在するのは %s）", ref.skill, ref.section, describeSections(declared)),
			})
		}
	}

	return findings
}

func describeSections(declared map[int]bool) string {
	var names []string
	for _, section := range slices.Sorted(maps.Keys(declared)) {
		names = append(names, fmt.Sprintf("§%d", section))
	}

	return strings.Join(names, " / ")
}
