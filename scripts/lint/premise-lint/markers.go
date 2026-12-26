package main

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	sideNone replaceSide = iota
	sideUpstream
	sideEscrow
)

var (
	blockBegin   = markerPattern("begin")
	blockEnd     = markerPattern("end")
	lineMarker   = markerPattern("line")
	replaceBegin = markerPattern("replace-begin")
	replaceWith  = markerPattern("replace-with")
	replaceEnd   = markerPattern("replace-end")

	escrowPattern = regexp.MustCompile(`^[ \t]*(?:(?://|#|%%)[ \t]*=[ \t]?(.*)|<!--[ \t]*=[ \t]?(.*)-->)$`)
)

type replaceSide int

type markerStripper struct {
	depth int
	side  replaceSide
}

func markerPattern(suffix string) *regexp.Regexp {
	return regexp.MustCompile(`(?://|#|%%|<!--)` + spaceClass + `*(?:boilerplate-only|sample-api):` + suffix + `\b`)
}

func survivingText(content string) string {
	var (
		stripper markerStripper
		out      []string
	)

	for line := range strings.SplitSeq(content, "\n") {
		if kept, ok := stripper.keep(line); ok {
			out = append(out, kept)
		}
	}

	return strings.Join(out, "\n")
}

func (m *markerStripper) keep(line string) (string, bool) {
	if m.enterReplaceSide(line) {
		return "", false
	}

	switch m.side {
	case sideUpstream:
		return "", false
	case sideEscrow:
		return uncommentEscrow(line), true
	case sideNone:
	}

	switch {
	case blockBegin.MatchString(line):
		m.depth++

		return "", false
	case blockEnd.MatchString(line):
		m.depth = max(0, m.depth-1)

		return "", false
	default:
		return line, m.depth == 0 && !lineMarker.MatchString(line)
	}
}

func (m *markerStripper) enterReplaceSide(line string) bool {
	switch {
	case replaceBegin.MatchString(line):
		m.side = sideUpstream
	case replaceWith.MatchString(line):
		m.side = sideEscrow
	case replaceEnd.MatchString(line):
		m.side = sideNone
	default:
		return false
	}

	return true
}

func uncommentEscrow(line string) string {
	matched := escrowPattern.FindStringSubmatchIndex(line)

	switch {
	case matched == nil:
		return line
	case matched[2] >= 0:
		return line[matched[2]:matched[3]]
	default:
		return strings.TrimRightFunc(line[matched[4]:matched[5]], unicode.IsSpace)
	}
}
