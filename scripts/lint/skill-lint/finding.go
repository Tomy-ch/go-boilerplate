package main

import (
	"cmp"
	"slices"
	"strings"

	"go-boilerplate/scripts/lib/lintreport"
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

	reported := make([]lintreport.Finding, 0, len(sorted))
	for _, f := range sorted {
		reported = append(reported, lintreport.Finding{File: f.file, Line: f.line, Message: "[" + f.rule + "] " + f.message})
	}

	return lintreport.Format(reported)
}
