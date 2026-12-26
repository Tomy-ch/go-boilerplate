package main

import (
	"regexp"
	"slices"
	"strings"
)

const (
	acrossSegments wildcardScope = iota
	withinSegment
)

var bracePattern = regexp.MustCompile(`\{([^{}]*)\}`)

type wildcardScope int

func hasWildcard(text string) bool { return strings.ContainsAny(text, "*<") }

func expandBraces(text string) []string {
	matched := bracePattern.FindStringSubmatchIndex(text)
	if matched == nil {
		return []string{text}
	}

	var expanded []string

	for alternative := range strings.SplitSeq(text[matched[2]:matched[3]], ",") {
		expanded = append(expanded, expandBraces(text[:matched[0]]+alternative+text[matched[1]:])...)
	}

	return expanded
}

func literalParentDir(text string) (string, bool) {
	segments := strings.Split(text, "/")

	wildcardAt := slices.IndexFunc(segments, hasWildcard)
	if wildcardAt <= 0 {
		return "", false
	}

	return strings.Join(segments[:wildcardAt], "/"), true
}

func placeholderPattern(text string, scope wildcardScope) *regexp.Regexp {
	named, anyChars := lineChar+"+", lineChar+"*"
	if scope == withinSegment {
		named, anyChars = "[^/]+", "[^/]*"
	}

	var out strings.Builder

	for text != "" {
		at := strings.IndexAny(text, "*<")
		if at < 0 {
			break
		}

		out.WriteString(regexp.QuoteMeta(text[:at]))
		text = text[at:]
		closing := strings.IndexByte(text, '>')

		switch {
		case text[0] == '<' && closing < 0:
			out.WriteString("<")

			text = text[1:]
		case text[0] == '<':
			out.WriteString(named)

			text = text[closing+1:]
		case scope == withinSegment && strings.HasPrefix(text, "**/"):
			out.WriteString("(?:[^/]+/)*")

			text = text[len("**/"):]
		case scope == withinSegment && strings.HasPrefix(text, "**"):
			out.WriteString(lineChar + "*")

			text = text[len("**"):]
		default:
			out.WriteString(anyChars)

			text = text[1:]
		}
	}

	return regexp.MustCompile("^" + out.String() + regexp.QuoteMeta(text) + "$")
}
