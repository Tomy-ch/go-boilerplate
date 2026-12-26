package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type finding struct {
	file    string
	line    int
	rule    string
	message string
}

func formatFindings(findings []finding) string {
	sorted := slices.Clone(findings)
	slices.SortStableFunc(sorted, func(a, b finding) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})

	var (
		lines   []string
		current string
	)

	for i, f := range sorted {
		if i == 0 || f.file != current {
			if i > 0 {
				lines = append(lines, "")
			}

			lines = append(lines, "  "+f.file)
			current = f.file
		}

		lines = append(lines, fmt.Sprintf("    :%d  [%s] %s", f.line, f.rule, f.message))
	}

	return strings.Join(lines, "\n")
}
