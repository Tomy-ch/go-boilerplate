package main

import (
	"regexp"
	"strings"
)

const versionPrefix = "  version: "

const (
	stampSkip stampKind = iota
	stampMissing
	stampUnchanged
	stampWrite
)

var (
	versionLinePattern   = regexp.MustCompile(`(?m)^ {2}version: [^\r\n]*`)
	releaseBranchPattern = regexp.MustCompile(`^release/v((?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*))$`)
)

type stampKind int

type stampPlan struct {
	kind    stampKind
	from    string
	to      string
	content string
}

func planStamp(ref string, readContent func() (string, error)) (stampPlan, error) {
	version, ok := deriveVersion(ref)
	if !ok {
		return stampPlan{kind: stampSkip}, nil
	}

	content, err := readContent()
	if err != nil {
		return stampPlan{}, err
	}

	current, ok := readVersion(content)

	switch {
	case !ok:
		return stampPlan{kind: stampMissing}, nil
	case current == version:
		return stampPlan{kind: stampUnchanged, from: current, to: version}, nil
	default:
		return stampPlan{
			kind: stampWrite, from: current, to: version, content: replaceVersion(content, version),
		}, nil
	}
}

func deriveVersion(ref string) (string, bool) {
	matched := releaseBranchPattern.FindStringSubmatch(ref)
	if matched == nil {
		return "", false
	}

	return matched[1], true
}

func readVersion(content string) (string, bool) {
	line := versionLinePattern.FindString(content)
	if line == "" {
		return "", false
	}

	return strings.TrimPrefix(line, versionPrefix), true
}

func replaceVersion(content, version string) string {
	loc := versionLinePattern.FindStringIndex(content)
	if loc == nil {
		return content
	}

	return content[:loc[0]] + versionPrefix + version + content[loc[1]:]
}
