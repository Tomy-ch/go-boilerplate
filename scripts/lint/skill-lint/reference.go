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

type sectionIndex map[string]map[float64]bool

func checkReferences(file, content string, repo *repository) []finding {
	var findings []finding

	for _, line := range checkedLines(content) {
		for _, span := range inlineCode(line.text) {
			for _, target := range makeTargetsIn(span) {
				if !repo.makeTargetExists(target) {
					findings = append(findings, finding{
						file, line.number, "make-ref", "存在しない make ターゲットを参照しています: `make " + target + "`",
					})
				}
			}

			if message := missingPath(span, path.Dir(file), repo); message != "" {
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

func missingPath(span, fromDir string, repo *repository) string {
	if repoPath, ok := repo.asRepoPath(span); ok {
		if repo.repoPathExists(repoPath, fromDir) {
			return ""
		}

		return "存在しないパスを参照しています: `" + span + "`"
	}

	if configFilePattern.MatchString(span) && !repo.configFileExists(span) {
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
				fmt.Sprintf("`%s` に存在しない節を参照しています: §%.0f（実在するのは %s）", ref.skill, ref.section, describeSections(declared)),
			})
		}
	}

	return findings
}

func describeSections(declared map[float64]bool) string {
	names := make([]string, 0, len(declared))
	for _, section := range slices.Sorted(maps.Keys(declared)) {
		names = append(names, fmt.Sprintf("§%.0f", section))
	}

	return strings.Join(names, " / ")
}
