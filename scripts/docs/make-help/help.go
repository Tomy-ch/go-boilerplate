package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const targetColumnWidth = 24

var (
	categoryPattern        = regexp.MustCompile(`^## (.*)`)
	documentedPhonyPattern = regexp.MustCompile(`^\.PHONY:([^#]*)##(.*)$`)
)

type makefileSource struct {
	path    string
	content string
}

type helpOutput struct {
	lines        []string
	undocumented []string
}

func renderHelp(sources []makefileSource) helpOutput {
	out := helpOutput{
		lines: []string{"📦 Makeターゲット一覧", "-------------------------------------------"},
	}

	for _, source := range sources {
		for line := range strings.SplitSeq(source.content, "\n") {
			if rendered := renderLine(line); rendered != nil {
				out.lines = append(out.lines, rendered...)

				continue
			}

			if strings.HasPrefix(line, ".PHONY:") && !strings.Contains(line, "##") {
				out.undocumented = append(out.undocumented, source.path+": "+strings.TrimSpace(line))
			}
		}
	}

	return out
}

func renderLine(line string) []string {
	if category := categoryPattern.FindStringSubmatch(line); category != nil {
		return []string{"", "📂 " + category[1]}
	}

	documented := documentedPhonyPattern.FindStringSubmatch(line)
	if documented == nil {
		return nil
	}

	description := strings.TrimLeftFunc(documented[2], unicode.IsSpace)

	var lines []string
	for target := range strings.FieldsSeq(documented[1]) {
		lines = append(lines, fmt.Sprintf("🛠  %-*s %s", targetColumnWidth, target, description))
	}

	return lines
}

func isMakefileSource(fileName string) bool {
	return strings.HasSuffix(fileName, ".mk")
}
